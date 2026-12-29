package api

import (
	"database/sql"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type object map[string]any

func problem(w http.ResponseWriter, status int, code string) {
	send(w, status, object{"error": object{"code": code, "message": strings.ToLower(strings.ReplaceAll(code, "_", " "))}})
}
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
func number(s string) int { i, _ := strconv.Atoi(s); return i }
func card(row record) object {
	o := object{}
	for k, v := range row {
		if v == "" {
			o[k] = nil
			continue
		}
		switch k {
		case "license_categories":
			o[k] = strings.Split(v, ";")
		case "year", "odometer_km", "last_service_odometer_km", "service_interval_km", "odometer_start", "odometer_end":
			o[k] = number(v)
		case "base_consumption_l_100km":
			o[k], _ = strconv.ParseFloat(v, 64)
		default:
			o[k] = v
		}
	}
	if row["waybill_id"] != "" {
		o["mileage_km"] = number(row["odometer_end"]) - number(row["odometer_start"])
	}
	return o
}
func registerReads(router chi.Router, pool *sql.DB) {
	for name := range reportFields {
		router.Get("/reports/"+name, func(w http.ResponseWriter, r *http.Request) {
			params, ok := reportParams(name, r)
			if !ok {
				bad(w, "INVALID_PARAMETER")
				return
			}
			report(w, r, pool, name, params)
		})
	}
	for _, name := range []string{"vehicles", "drivers", "waybills"} {
		path := "/" + name
		handler := func(w http.ResponseWriter, r *http.Request) {
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				bad(w, "INVALID_PARAMETER")
				return
			}
			params := record{}
			limit, offset := 100, 0
			for k, vs := range q {
				v := vs[0]
				valid := false
				switch k {
				case "limit", "offset":
					i, e := strconv.Atoi(v)
					valid = integer.MatchString(v) && e == nil
					if k == "limit" {
						limit = i
						valid = valid && i >= 1 && i <= 1000
					} else {
						offset = i
					}
				case "from", "to":
					date, e := time.Parse(time.DateOnly, v)
					valid = e == nil && date.Year() > 0 && name == "waybills"
				case "vehicle_id", "driver_id":
					valid = name == "waybills" && patterns[k].MatchString(v)
				case "fuel_type":
					valid = name == "vehicles" && oneOf(v, "diesel", "gas", "petrol")
				case "status":
					valid = name == "vehicles" && oneOf(v, "active", "decommissioned") || name == "drivers" && oneOf(v, "active", "dismissed")
				case "type":
					valid = name == "vehicles" && oneOf(v, "car", "truck", "bus")
				}
				if !valid || len(vs) != 1 {
					bad(w, "INVALID_PARAMETER")
					return
				}
				params[k] = v
			}
			if params["to"] != "" && params["from"] > params["to"] {
				bad(w, "INVALID_PARAMETER")
				return
			}
			id := chi.URLParam(r, "id")
			if id != "" && !patterns[columns[name][0]].MatchString(id) {
				problem(w, 404, "NOT_FOUND")
				return
			}
			rows, e := pool.QueryContext(r.Context(), `SELECT payload FROM fleet_records WHERE dataset=$1 AND ($2='' OR id=$2) ORDER BY payload->>'departure_at',id`, name, id)
			if e != nil {
				failure(w, e)
				return
			}
			defer rows.Close()
			items := []object{}
			total := 0
			for rows.Next() {
				var raw []byte
				if e = rows.Scan(&raw); e != nil {
					failure(w, e)
					return
				}
				var row record
				if e = json.Unmarshal(raw, &row); e != nil {
					failure(w, e)
					return
				}
				if id != "" {
					send(w, 200, card(row))
					return
				}
				match := true
				for _, k := range []string{"type", "status", "fuel_type", "vehicle_id", "driver_id"} {
					if params[k] != "" && params[k] != row[k] {
						match = false
					}
				}
				if !match || name == "waybills" && !inPeriod(row["departure_at"], params) {
					continue
				}
				if total >= offset && len(items) < limit {
					items = append(items, card(row))
				}
				total++
			}
			if e = rows.Err(); e != nil {
				failure(w, e)
				return
			}
			if id != "" {
				problem(w, 404, "NOT_FOUND")
				return
			}
			send(w, 200, object{"items": items, "total": total, "limit": limit, "offset": offset})
		}
		router.Get(path, handler)
		router.Get(path+"/{id}", handler)
	}
}
func inPeriod(timestamp string, p record) bool {
	day := timestamp[:10]
	return day >= p["from"] && (p["to"] == "" || day <= p["to"])
}
