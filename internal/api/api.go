package api

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"
)

var columns = map[string][]string{
	"drivers":      strings.Split("driver_id,full_name,license_number,license_categories,license_valid_until,hired_at,status", ","),
	"fuel_norms":   strings.Split("fuel_type,season,coefficient", ","),
	"fuel_records": strings.Split("record_id,vehicle_id,driver_id,filled_at,liters,price_per_liter,station", ","),
	"maintenance":  strings.Split("maintenance_id,vehicle_id,type,started_at,finished_at,odometer_km,cost,description", ","),
	"vehicles":     strings.Split("vehicle_id,plate,brand,model,type,year,fuel_type,base_consumption_l_100km,odometer_km,last_service_odometer_km,service_interval_km,license_category,status", ","),
	"waybills":     strings.Split("waybill_id,vehicle_id,driver_id,departure_at,return_at,odometer_start,odometer_end,route_description", ","),
}

type issue struct {
	Row  int    `json:"row"`
	Code string `json:"code"`
}
type result struct {
	Total    int     `json:"total"`
	Accepted int     `json:"accepted"`
	Rejected int     `json:"rejected"`
	Skipped  int     `json:"skipped"`
	Errors   []issue `json:"errors"`
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func bad(w http.ResponseWriter, code string) {
	send(w, 400, map[string]any{"error": map[string]string{"code": code, "message": strings.ToLower(strings.ReplaceAll(code, "_", " "))}})
}
func failure(w http.ResponseWriter, e error) { log.Print(e); http.Error(w, "storage unavailable", 500) }
func NewRouter(pool *sql.DB) http.Handler {
	router := chi.NewRouter()
	router.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		counts := map[string]int{}
		for n := range columns {
			counts[n] = 0
		}
		rows, e := pool.QueryContext(r.Context(), "SELECT dataset,count(*) FROM fleet_records GROUP BY dataset")
		if e != nil {
			failure(w, e)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var n string
			var c int
			if e = rows.Scan(&n, &c); e != nil {
				failure(w, e)
				return
			}
			counts[n] = c
		}
		if e = rows.Err(); e != nil {
			failure(w, e)
			return
		}
		send(w, 200, map[string]any{"status": "ok", "records": counts})
	})
	router.Post("/import/{dataset}", func(w http.ResponseWriter, r *http.Request) {
		n := chi.URLParam(r, "dataset")
		fields, ok := columns[n]
		if !ok {
			bad(w, "UNKNOWN_DATASET")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
		f, _, e := r.FormFile("file")
		if e != nil {
			bad(w, "FILE_REQUIRED")
			return
		}
		defer f.Close()
		b, e := io.ReadAll(f)
		if e != nil {
			bad(w, "FILE_REQUIRED")
			return
		}
		if !utf8.Valid(b) {
			bad(w, "INVALID_ENCODING")
			return
		}
		b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(b)) == 0 {
			bad(w, "EMPTY_FILE")
			return
		}
		reader := csv.NewReader(bytes.NewReader(b))
		header, e := reader.Read()
		if e != nil {
			bad(w, "MISSING_COLUMNS")
			return
		}
		index := map[string]int{}
		for i, k := range header {
			key := strings.TrimSpace(k)
			if _, duplicate := index[key]; duplicate {
				bad(w, "MISSING_COLUMNS")
				return
			}
			index[key] = i
		}
		for _, k := range fields {
			if _, ok := index[k]; !ok {
				bad(w, "MISSING_COLUMNS")
				return
			}
		}
		res, e := storeRows(r, pool, n, reader, index)
		if e != nil {
			failure(w, e)
			return
		}
		send(w, 200, res)
	})
	registerReads(router, pool)
	return router
}

type record map[string]string

func storeRows(r *http.Request, pool *sql.DB, n string, reader *csv.Reader, index map[string]int) (result, error) {
	out := result{Errors: []issue{}}
	ctx := r.Context()
	tx, e := pool.BeginTx(ctx, nil)
	if e != nil {
		return out, e
	}
	defer tx.Rollback()
	// Serialize imports so reference and uniqueness checks see the previous commit.
	if _, e = tx.ExecContext(ctx, "LOCK TABLE fleet_records IN SHARE ROW EXCLUSIVE MODE"); e != nil {
		return out, e
	}
	rows, e := tx.QueryContext(ctx, "SELECT dataset,id,coalesce(alt,'') FROM fleet_records WHERE dataset IN ('vehicles','drivers',$1)", n)
	if e != nil {
		return out, e
	}
	ids := map[string]bool{}
	alts := map[string]bool{}
	for rows.Next() {
		var kind, id, alt string
		if e = rows.Scan(&kind, &id, &alt); e != nil {
			rows.Close()
			return out, e
		}
		ids[kind+":"+id] = true
		if kind == n && alt != "" {
			alts[alt] = true
		}
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	stmt, e := tx.PrepareContext(ctx, pq.CopyIn("fleet_records", "dataset", "id", "alt", "payload"))
	if e != nil {
		return out, e
	}
	defer stmt.Close()
	reject := func(line int, code string) { out.Rejected++; out.Errors = append(out.Errors, issue{line, code}) }
	for {
		values, err := reader.Read()
		if err == io.EOF {
			break
		}
		out.Total++
		if err != nil {
			reject(err.(*csv.ParseError).StartLine, "PARSE_ERROR")
			continue
		}
		line, _ := reader.FieldPos(0)
		row := record{}
		for _, k := range columns[n] {
			row[k] = strings.TrimSpace(values[index[k]])
		}
		if code := validate(n, row, ids); code != "" {
			reject(line, code)
			continue
		}
		id := row[columns[n][0]]
		if n == "fuel_norms" {
			id += ":" + row["season"]
		}
		key := n + ":" + id
		if ids[key] {
			out.Skipped++
			continue
		}
		var alt any
		if a := row["plate"] + row["license_number"]; a != "" {
			if alts[a] {
				reject(line, "UNIQUE_VIOLATION")
				continue
			}
			alt = a
			alts[a] = true
		}
		payload, err := json.Marshal(row)
		if err != nil {
			return out, err
		}
		if _, e = stmt.ExecContext(ctx, n, id, alt, string(payload)); e != nil {
			return out, e
		}
		ids[key] = true
		out.Accepted++
	}
	if _, e = stmt.ExecContext(ctx); e != nil {
		return out, e
	}
	if e = stmt.Close(); e != nil {
		return out, e
	}
	return out, tx.Commit()
}
