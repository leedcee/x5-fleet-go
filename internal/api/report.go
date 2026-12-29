package api

import (
	"database/sql"
	"encoding/json"
	"math/big"
	"net/http"
	"sort"
	"strings"
)

var violationTypes = []string{"VEHICLE_OVERLAP", "DRIVER_OVERLAP", "LICENSE_CATEGORY_MISMATCH", "LICENSE_EXPIRED", "ODOMETER_GAP", "VEHICLE_DECOMMISSIONED", "VEHICLE_IN_MAINTENANCE", "MAINTENANCE_OVERDUE", "FUEL_OVERRUN"}

type violation struct {
	Kind        string `json:"type"`
	At          string `json:"occurred_at"`
	Vehicle     string `json:"vehicle_id"`
	Driver      any    `json:"driver_id"`
	SubjectType string `json:"subject_type"`
	Subject     string `json:"subject_id"`
	Related     any    `json:"related_id"`
	Details     object `json:"details"`
}

func report(w http.ResponseWriter, r *http.Request, pool *sql.DB, p record) {
	rows, e := pool.QueryContext(r.Context(), `SELECT dataset,id,payload FROM fleet_records ORDER BY coalesce(payload->>'departure_at',payload->>'started_at'),id`)
	if e != nil {
		failure(w, e)
		return
	}
	defer rows.Close()
	data := map[string]map[string]record{}
	for n := range columns {
		data[n] = map[string]record{}
	}
	services := map[string][]record{}
	var bills []record
	for rows.Next() {
		var n, id string
		var raw []byte
		if e = rows.Scan(&n, &id, &raw); e != nil {
			failure(w, e)
			return
		}
		var row record
		if e = json.Unmarshal(raw, &row); e != nil {
			failure(w, e)
			return
		}
		switch n {
		case "waybills":
			bills = append(bills, row)
		case "maintenance":
			v := row["vehicle_id"]
			services[v] = append(services[v], row)
		default:
			data[n][id] = row
		}
	}
	if e = rows.Err(); e != nil {
		failure(w, e)
		return
	}
	out := []violation{}
	active := map[string][]record{}
	previous := map[string]record{}
	overdue := map[string]int{}
	months := map[monthKey]*usage{}
	fuel := p["type"] == "" || p["type"] == "FUEL_OVERRUN"
	for _, b := range bills {
		v, d, at, id := b["vehicle_id"], b["driver_id"], b["departure_at"], b["waybill_id"]
		car, driver := data["vehicles"][v], data["drivers"][d]
		start, end := number(b["odometer_start"]), number(b["odometer_end"])
		add := func(kind, related string, details object) {
			if (p["type"] == "" || p["type"] == kind) && inPeriod(at, p) {
				out = append(out, violation{kind, at, v, d, "waybill", id, nullable(related), details})
			}
		}
		for _, key := range []string{v, d} {
			kind := "VEHICLE_OVERLAP"
			if key == d {
				kind = "DRIVER_OVERLAP"
			}
			keep := active[key][:0]
			for _, old := range active[key] {
				if old["return_at"] > at {
					add(kind, old["waybill_id"], object{"related_departure_at": old["departure_at"], "related_return_at": old["return_at"]})
					keep = append(keep, old)
				}
			}
			active[key] = append(keep, b)
		}
		cats := strings.Split(driver["license_categories"], ";")
		if !oneOf(car["license_category"], cats...) {
			add("LICENSE_CATEGORY_MISMATCH", "", object{"required": car["license_category"], "driver_categories": cats})
		}
		if driver["license_valid_until"] < at[:10] {
			add("LICENSE_EXPIRED", "", object{"license_valid_until": driver["license_valid_until"]})
		}
		if car["status"] == "decommissioned" {
			add("VEHICLE_DECOMMISSIONED", "", object{})
		}
		prev := previous[v]
		expected := number(car["odometer_km"])
		if prev != nil {
			expected = number(prev["odometer_end"])
		}
		if start < expected || start-expected > 5 {
			add("ODOMETER_GAP", prev["waybill_id"], object{"expected": expected, "actual": start, "delta": start - expected})
		}
		previous[v] = b
		base := car["last_service_odometer_km"]
		if base == "" {
			base = car["odometer_km"]
		}
		found := false
		for _, m := range services[v] {
			if m["started_at"] >= b["return_at"] {
				break
			}
			if m["type"] == "scheduled" && m["started_at"] <= at {
				base = m["odometer_km"]
			}
			if !found && (m["finished_at"] == "" || m["finished_at"] > at && m["finished_at"] > m["started_at"]) {
				add("VEHICLE_IN_MAINTENANCE", m["maintenance_id"], object{"maintenance_type": m["type"], "started_at": m["started_at"], "finished_at": nullable(m["finished_at"])})
				found = true
			}
		}
		odo, interval := number(base), number(car["service_interval_km"])
		if last, ok := overdue[v]; ok && last != odo {
			delete(overdue, v)
		}
		if _, ok := overdue[v]; !ok && end-odo > interval {
			add("MAINTENANCE_OVERDUE", "", object{"service_odometer": odo, "odometer_end": end, "km_since_service": end - odo, "service_interval_km": interval})
			overdue[v] = odo
		}
		if fuel {
			season := "winter"
			if at[5:7] >= "04" && at[5:7] <= "10" {
				season = "summer"
			}
			norm := data["fuel_norms"][car["fuel_type"]+":"+season]
			if norm == nil {
				problem(w, 422, "FUEL_NORM_MISSING")
				return
			}
			u := bucket(months, v, at)
			u.km += end - start
			liters := big.NewRat(int64(end-start), 100)
			liters.Mul(liters, rat(car["base_consumption_l_100km"]))
			liters.Mul(liters, rat(norm["coefficient"]))
			u.norm.Add(&u.norm, liters)
		}
	}
	if fuel {
		for _, f := range data["fuel_records"] {
			u := bucket(months, f["vehicle_id"], f["filled_at"])
			u.actual.Add(&u.actual, rat(f["liters"]))
		}
		for k, u := range months {
			at := k.month + "-01T00:00:00"
			if !inPeriod(at, p) || u.actual.Cmp(new(big.Rat).Mul(&u.norm, big.NewRat(11, 10))) <= 0 {
				continue
			}
			var pct any
			if u.norm.Sign() > 0 {
				delta := new(big.Rat).Sub(&u.actual, &u.norm)
				delta.Quo(delta, &u.norm)
				delta.Mul(delta, big.NewRat(100, 1))
				pct = json.Number(delta.FloatString(1))
			}
			out = append(out, violation{"FUEL_OVERRUN", at, k.vehicle, nil, "vehicle_month", k.vehicle, nil, object{"year": number(k.month[:4]), "month": number(k.month[5:]), "mileage_km": u.km, "norm_liters": json.Number(u.norm.FloatString(2)), "actual_liters": json.Number(u.actual.FloatString(2)), "deviation_pct": pct}})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.At != b.At {
			return a.At < b.At
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		x, _ := a.Related.(string)
		y, _ := b.Related.(string)
		return x < y
	})
	send(w, 200, object{"report": "violations", "params": p, "rows": out})
}

type monthKey struct{ vehicle, month string }
type usage struct {
	km           int
	norm, actual big.Rat
}

func bucket(m map[monthKey]*usage, v, at string) *usage {
	k := monthKey{v, at[:7]}
	if m[k] == nil {
		m[k] = new(usage)
	}
	return m[k]
}
func rat(s string) *big.Rat { x, _ := new(big.Rat).SetString(s); return x }
