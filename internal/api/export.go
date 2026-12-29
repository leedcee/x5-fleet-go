package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var reportFields = map[string]string{
	"fuel":            "vehicle_id plate fuel_type mileage_km norm_liters actual_liters deviation_liters deviation_pct overrun",
	"maintenance-due": "vehicle_id plate current_odometer_km service_odometer_km last_service_at service_interval_km km_since_service km_remaining status",
	"utilization":     "vehicle_id plate type days_in_month days_on_line days_in_maintenance days_idle utilization",
	"drivers":         "driver_id full_name trips mileage_km violations",
	"violations":      "type occurred_at vehicle_id driver_id subject_type subject_id related_id details",
}

func monthOf(p record) string { return fmt.Sprintf("%04d-%02d", number(p["year"]), number(p["month"])) }
func reportParams(name string, r *http.Request) (record, bool) {
	p := record{}
	monthly := oneOf(name, "fuel", "drivers", "utilization")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for k, vs := range q {
		if len(vs) != 1 {
			return nil, false
		}
		v := vs[0]
		valid := false
		switch k {
		case "format":
			valid = oneOf(v, "json", "csv")
		case "year":
			valid = monthly && integer.MatchString(v) && number(v) >= 2000 && number(v) <= 2100
		case "month":
			valid = monthly && integer.MatchString(v) && number(v) >= 1 && number(v) <= 12
		case "from", "to", "as_of":
			t, e := time.Parse(time.DateOnly, v)
			valid = e == nil && t.Year() > 0 && (k == "as_of" && name == "maintenance-due" || k != "as_of" && name == "violations")
		case "type":
			valid = name == "violations" && oneOf(v, violationTypes...)
		}
		if !valid {
			return nil, false
		}
		p[k] = v
	}
	if monthly && (p["year"] == "" || p["month"] == "") {
		return nil, false
	}
	if name == "maintenance-due" && p["as_of"] == "" {
		return nil, false
	}
	return p, p["to"] == "" || p["from"] <= p["to"]
}

func writeReport[T any](w http.ResponseWriter, name string, p record, rows []T) {
	if p["format"] != "csv" {
		params := object{}
		for k, v := range p {
			switch k {
			case "year", "month":
				params[k] = number(v)
			case "format":
			default:
				params[k] = v
			}
		}
		send(w, 200, object{"report": name, "params": params, "rows": rows})
		return
	}
	fields := strings.Fields(reportFields[name])
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+name+".csv")
	writer := csv.NewWriter(w)
	defer writer.Flush()
	if writer.Write(fields) != nil {
		return
	}
	for _, row := range rows {
		raw, e := json.Marshal(row)
		if e != nil {
			return
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return
		}
		line := make([]string, len(fields))
		for i, k := range fields {
			val := obj[k]
			if len(val) == 0 || bytes.Equal(val, []byte("null")) {
				continue
			}
			if val[0] == '"' {
				if json.Unmarshal(val, &line[i]) != nil {
					return
				}
			} else {
				line[i] = string(val)
			}
		}
		if writer.Write(line) != nil {
			return
		}
	}
}
