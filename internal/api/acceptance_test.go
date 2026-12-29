package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fleet/internal/db"
	"github.com/stretchr/testify/require"
)

func getResponse(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestInvalidParameters(t *testing.T) {
	h := NewRouter(nil)
	for _, path := range []string{
		"/vehicles?limit=1001", "/vehicles?offset=-1", "/drivers?status=unknown", "/drivers?limit=1&limit=2",
		"/waybills?from=2025-02-29", "/waybills?from=0000-01-01", "/vehicles?limit=1;offset=2",
		"/reports/fuel?year=2101&month=1", "/reports/fuel?year=2025&month=1&format=xml",
		"/reports/drivers?year=2025", "/reports/utilization?month=0&year=2025",
		"/reports/maintenance-due?as_of=2025-02-30", "/reports/violations?type=bad",
		"/reports/violations?from=2025-07-02&to=2025-07-01", "/reports/violations?type=%ZZ",
	} {
		t.Run(path, func(t *testing.T) {
			w := getResponse(h, path)
			require.Equal(t, 400, w.Code)
			var body map[string]record
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, "INVALID_PARAMETER", body["error"]["code"])
		})
	}
}

func uploadCSV(t *testing.T, h http.Handler, name, content string, status int) result {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreateFormFile("file", "input.csv")
	require.NoError(t, err)
	_, err = part.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req := httptest.NewRequest("POST", "/import/"+name, &buf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	var body result
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body
}

func TestImportAndReports(t *testing.T) {
	ctx := context.Background()
	pool, err := db.Connect(ctx)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Migrate(ctx, pool))
	_, err = pool.ExecContext(ctx, "CREATE TEMP TABLE fleet_records (LIKE public.fleet_records INCLUDING ALL)")
	require.NoError(t, err)
	h := NewRouter(pool)
	uploadCSV(t, h, "vehicles", "vehicle_id;plate\nV-001;А000АА77\n", 400)
	header := func(n string) string { return strings.Join(columns[n], ",") + "\n" }
	for _, line := range []string{"junk", "\"broken", "WB-000001,V-001,D-001,bad,2025-01-01T10:00:00,1,2,"} {
		res := uploadCSV(t, h, "waybills", header("waybills")+line+"\n", 200)
		require.Zero(t, res.Accepted)
		require.Equal(t, 1, res.Rejected)
		require.Len(t, res.Errors, 1)
		require.Equal(t, 2, res.Errors[0].Row)
	}
	add := func(name, line string) {
		t.Helper()
		data := header(name) + line + "\n"
		require.Equal(t, 1, uploadCSV(t, h, name, data, 200).Accepted)
		require.Equal(t, 1, uploadCSV(t, h, name, data, 200).Skipped)
	}
	add("vehicles", "V-001,А000АА77,Test,Model,car,2020,petrol,10.0,1000,,10000,B,active")
	add("drivers", "D-001,Test Driver,00 00 000001,B,2025-01-01,2020-01-01,active")
	add("waybills", "WB-000001,V-001,D-001,2025-01-01T10:00:00,2025-01-01T12:00:00,1006,1106,")
	for _, path := range []string{"/reports/violations", "/reports/fuel?year=2025&month=1"} {
		w := getResponse(h, path)
		require.Equal(t, 422, w.Code)
		require.Contains(t, w.Body.String(), "FUEL_NORM_MISSING")
	}
	add("fuel_norms", "petrol,winter,1.00")
	add("fuel_records", "F-000001,V-001,,2025-01-01T12:00:00,11.00,10.00,")
	add("maintenance", "M-00001,V-001,repair,2025-01-01T12:00:00,,1106,1.00,")
	health := getResponse(h, "/health")
	require.JSONEq(t, `{"status":"ok","records":{"vehicles":1,"drivers":1,"waybills":1,"fuel_norms":1,"fuel_records":1,"maintenance":1}}`, health.Body.String())
	report := getResponse(h, "/reports/violations")
	var body struct{ Rows []violation }
	require.NoError(t, json.Unmarshal(report.Body.Bytes(), &body))
	require.Len(t, body.Rows, 1)
	require.Equal(t, "ODOMETER_GAP", body.Rows[0].Kind)
	w := getResponse(h, "/reports/violations?format=csv")
	records, err := csv.NewReader(w.Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.JSONEq(t, `{"expected":1000,"actual":1006,"delta":6}`, records[1][7])
	require.NoError(t, db.Migrate(ctx, pool))
	restarted := NewRouter(pool)
	require.JSONEq(t, health.Body.String(), getResponse(restarted, "/health").Body.String())
	require.JSONEq(t, report.Body.String(), getResponse(restarted, "/reports/violations").Body.String())
}
