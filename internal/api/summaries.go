package api

import (
	"encoding/json"
	"math/big"
	"math/bits"
	"sort"
	"time"
)

type fuelRow struct {
	VehicleID       string      `json:"vehicle_id"`
	Plate           string      `json:"plate"`
	FuelType        string      `json:"fuel_type"`
	MileageKm       int         `json:"mileage_km"`
	NormLiters      json.Number `json:"norm_liters"`
	ActualLiters    json.Number `json:"actual_liters"`
	DeviationLiters json.Number `json:"deviation_liters"`
	DeviationPct    any         `json:"deviation_pct"`
	Overrun         bool        `json:"overrun"`
}
type dueRow struct {
	VehicleID         string `json:"vehicle_id"`
	Plate             string `json:"plate"`
	CurrentOdometerKm int    `json:"current_odometer_km"`
	ServiceOdometerKm int    `json:"service_odometer_km"`
	LastServiceAt     any    `json:"last_service_at"`
	ServiceIntervalKm int    `json:"service_interval_km"`
	KmSinceService    int    `json:"km_since_service"`
	KmRemaining       int    `json:"km_remaining"`
	Status            string `json:"status"`
}
type utilRow struct {
	VehicleID         string      `json:"vehicle_id"`
	Plate             string      `json:"plate"`
	Type              string      `json:"type"`
	DaysInMonth       int         `json:"days_in_month"`
	DaysOnLine        int         `json:"days_on_line"`
	DaysInMaintenance int         `json:"days_in_maintenance"`
	DaysIDle          int         `json:"days_idle"`
	Utilization       json.Number `json:"utilization"`
}
type driverRow struct {
	DriverID   string `json:"driver_id"`
	FullName   string `json:"full_name"`
	Trips      int    `json:"trips"`
	MileageKm  int    `json:"mileage_km"`
	Violations int    `json:"violations"`
}

func consumption(data map[string]map[string]record, bills []record, month string) map[monthKey]*usage {
	months := map[monthKey]*usage{}
	for _, b := range bills {
		at, v := b["departure_at"], b["vehicle_id"]
		if month != "" && at[:7] != month {
			continue
		}
		car := data["vehicles"][v]
		season := "winter"
		if at[5:7] >= "04" && at[5:7] <= "10" {
			season = "summer"
		}
		norm := data["fuel_norms"][car["fuel_type"]+":"+season]
		if norm == nil {
			return nil
		}
		u := bucket(months, v, at)
		km := number(b["odometer_end"]) - number(b["odometer_start"])
		u.km += km
		liters := big.NewRat(int64(km), 100)
		liters.Mul(liters, rat(car["base_consumption_l_100km"]))
		liters.Mul(liters, rat(norm["coefficient"]))
		u.norm.Add(&u.norm, liters)
	}
	for _, f := range data["fuel_records"] {
		if month != "" && f["filled_at"][:7] != month {
			continue
		}
		u := bucket(months, f["vehicle_id"], f["filled_at"])
		u.actual.Add(&u.actual, rat(f["liters"]))
	}
	return months
}
func (u *usage) overrun() bool {
	return u.actual.Cmp(new(big.Rat).Mul(&u.norm, big.NewRat(11, 10))) > 0
}
func (u *usage) percent() any {
	if u.norm.Sign() == 0 {
		return nil
	}
	d := new(big.Rat).Sub(&u.actual, &u.norm)
	d.Quo(d, &u.norm)
	return json.Number(d.Mul(d, big.NewRat(100, 1)).FloatString(1))
}
func fuelRows(months map[monthKey]*usage, cars map[string]record) []fuelRow {
	rows := []fuelRow{}
	for k, u := range months {
		c := cars[k.vehicle]
		delta := new(big.Rat).Sub(&u.actual, &u.norm)
		rows = append(rows, fuelRow{k.vehicle, c["plate"], c["fuel_type"], u.km, json.Number(u.norm.FloatString(2)), json.Number(u.actual.FloatString(2)), json.Number(delta.FloatString(2)), u.percent(), u.overrun()})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].VehicleID < rows[j].VehicleID })
	return rows
}

func maintenanceDue(cars map[string]record, services map[string][]record, bills []record, day string) []dueRow {
	latest := map[string]record{}
	for _, b := range bills {
		v, at := b["vehicle_id"], b["return_at"]
		if at[:10] <= day && at >= latest[v]["return_at"] {
			latest[v] = b
		}
	}
	rows := []dueRow{}
	for v, c := range cars {
		if c["status"] != "active" {
			continue
		}
		current := number(c["odometer_km"])
		base := current
		if c["last_service_odometer_km"] != "" {
			base = number(c["last_service_odometer_km"])
		}
		if b := latest[v]; b != nil {
			current = number(b["odometer_end"])
		}
		var last any
		for _, m := range services[v] {
			if m["started_at"][:10] > day {
				break
			}
			if m["type"] == "scheduled" {
				base = number(m["odometer_km"])
				last = m["started_at"]
			}
		}
		current = max(current, base)
		interval := number(c["service_interval_km"])
		since := current - base
		left := interval - since
		status := "ok"
		if left < 0 {
			status = "overdue"
		} else if left <= interval/10 {
			status = "due_soon"
		}
		rows = append(rows, dueRow{v, c["plate"], current, base, last, interval, since, left, status})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].KmRemaining != rows[j].KmRemaining {
			return rows[i].KmRemaining < rows[j].KmRemaining
		}
		return rows[i].VehicleID < rows[j].VehicleID
	})
	return rows
}

func utilization(cars map[string]record, services map[string][]record, bills []record, month string) []utilRow {
	first, _ := time.Parse("2006-01", month)
	days := first.AddDate(0, 1, -1).Day()
	boundaries := make([]string, days+1)
	for i := range boundaries {
		boundaries[i] = first.AddDate(0, 0, i).Format("2006-01-02T15:04:05")
	}
	mask := func(start, end string) uint32 {
		if start >= boundaries[days] || end != "" && (end <= boundaries[0] || end <= start) {
			return 0
		}
		var result uint32
		for i := 0; i < days; i++ {
			if start < boundaries[i+1] && (end == "" || end > boundaries[i]) {
				result |= 1 << i
			}
		}
		return result
	}
	line := map[string]uint32{}
	for _, b := range bills {
		line[b["vehicle_id"]] |= mask(b["departure_at"], b["return_at"])
	}
	rows := []utilRow{}
	for v, c := range cars {
		if c["status"] != "active" {
			continue
		}
		var service uint32
		for _, m := range services[v] {
			service |= mask(m["started_at"], m["finished_at"])
		}
		count := bits.OnesCount32(line[v])
		ratio := big.NewRat(int64(count), int64(days))
		rows = append(rows, utilRow{v, c["plate"], c["type"], days, count, bits.OnesCount32(service), days - bits.OnesCount32(service|line[v]), json.Number(ratio.FloatString(3))})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].VehicleID < rows[j].VehicleID })
	return rows
}
func driverRows(drivers map[string]record, bills []record, events []violation, month string) []driverRow {
	stats := map[string]driverRow{}
	for _, b := range bills {
		if b["departure_at"][:7] != month {
			continue
		}
		d := b["driver_id"]
		s := stats[d]
		s.Trips++
		s.MileageKm += number(b["odometer_end"]) - number(b["odometer_start"])
		stats[d] = s
	}
	for _, e := range events {
		if e.At[:7] != month || !oneOf(e.Kind, "DRIVER_OVERLAP", "LICENSE_CATEGORY_MISMATCH", "LICENSE_EXPIRED") {
			continue
		}
		d := e.Driver.(string)
		s := stats[d]
		s.Violations++
		stats[d] = s
	}
	rows := []driverRow{}
	for d, s := range stats {
		s.DriverID = d
		s.FullName = drivers[d]["full_name"]
		rows = append(rows, s)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].DriverID < rows[j].DriverID })
	return rows
}
