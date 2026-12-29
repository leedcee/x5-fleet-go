package api

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	format     = "INVALID_FORMAT"
	value      = "INVALID_VALUE"
	cross      = "CROSS_FIELD_VIOLATION"
	missingRef = "REFERENCE_NOT_FOUND"
)

var patterns = map[string]*regexp.Regexp{
	"vehicle_id":     regexp.MustCompile("^V-[0-9]{3}$"),
	"driver_id":      regexp.MustCompile("^D-[0-9]{3}$"),
	"waybill_id":     regexp.MustCompile("^WB-[0-9]{6}$"),
	"record_id":      regexp.MustCompile("^F-[0-9]{6}$"),
	"maintenance_id": regexp.MustCompile("^M-[0-9]{5}$"),
	"license_number": regexp.MustCompile("^[0-9]{2} [0-9]{2} [0-9]{6}$"),
	"plate":          regexp.MustCompile("^[АВЕКМНОРСТУХ][0-9]{3}[АВЕКМНОРСТУХ]{2}[0-9]{2,3}$"),
}
var integer = regexp.MustCompile("^[0-9]+$")
var decimal = regexp.MustCompile("^[0-9]+([.][0-9]+)?$")
var optional = map[string]bool{"last_service_odometer_km": true, "finished_at": true, "route_description": true, "station": true, "description": true}

func oneOf(s string, choices ...string) bool { return slices.Contains(choices, s) }
func validate(n string, r record, ids map[string]bool) string {
	for k, v := range r {
		if v == "" && !optional[k] && !(n == "fuel_records" && k == "driver_id") {
			return "REQUIRED_FIELD_MISSING"
		}
	}
	nums := map[string]float64{}
	for k, v := range r {
		if v == "" {
			continue
		}
		if strings.ContainsRune(v, 0) {
			return format
		}
		if re := patterns[k]; re != nil && !re.MatchString(v) {
			return format
		}
		switch k {
		case "hired_at", "license_valid_until", "departure_at", "return_at", "started_at", "finished_at", "filled_at":
			layout := "2006-01-02T15:04:05"
			if k == "hired_at" || k == "license_valid_until" {
				layout = time.DateOnly
			}
			if _, err := time.Parse(layout, v); err != nil || len(v) != len(layout) {
				return format
			}
		case "year", "odometer_km", "last_service_odometer_km", "service_interval_km", "odometer_start", "odometer_end", "liters", "price_per_liter", "cost", "coefficient", "base_consumption_l_100km":
			re := integer
			if oneOf(k, "liters", "price_per_liter", "cost", "coefficient", "base_consumption_l_100km") {
				re = decimal
			}
			if !re.MatchString(v) {
				return format
			}
			x, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return format
			}
			nums[k] = x
		}
	}
	for k, x := range nums {
		if strings.Contains(k, "odometer") && x > 2000000 {
			return value
		}
		if x == 0 && !strings.Contains(k, "odometer") && k != "cost" {
			return value
		}
	}
	if fuel, ok := r["fuel_type"]; ok && !oneOf(fuel, "diesel", "petrol", "gas") {
		return value
	}
	switch n {
	case "vehicles":
		if !oneOf(r["type"], "car", "truck", "bus") || !oneOf(r["status"], "active", "decommissioned") || !oneOf(r["license_category"], "B", "C", "D") || nums["year"] < 1990 || nums["year"] > float64(time.Now().Year()) {
			return value
		}
		if nums["last_service_odometer_km"] > nums["odometer_km"] {
			return cross
		}
	case "drivers":
		if !oneOf(r["status"], "active", "dismissed") {
			return value
		}
		for _, c := range strings.Split(r["license_categories"], ";") {
			if !oneOf(c, "B", "C", "D") {
				return value
			}
		}
	case "fuel_norms":
		if !oneOf(r["season"], "summer", "winter") || nums["coefficient"] > 2 {
			return value
		}
	case "waybills":
		if r["departure_at"] >= r["return_at"] || nums["odometer_start"] > nums["odometer_end"] {
			return cross
		}
	case "maintenance":
		if !oneOf(r["type"], "scheduled", "repair") {
			return value
		}
		if r["finished_at"] != "" && r["finished_at"] < r["started_at"] {
			return cross
		}
	}
	if n == "maintenance" || n == "waybills" || n == "fuel_records" {
		if !ids["vehicles:"+r["vehicle_id"]] || r["driver_id"] != "" && !ids["drivers:"+r["driver_id"]] {
			return missingRef
		}
	}
	return ""
}
