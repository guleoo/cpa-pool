package apptest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	backendApp "cpa-pool/backend/internal/app"
	"cpa-pool/backend/internal/testutil"
)

func newExternalTestApp(t *testing.T, opts ...backendApp.NewOptions) *backendApp.App {
	t.Helper()
	return newExternalTestAppInDir(t, t.TempDir(), opts...)
}

func newExternalTestAppInDir(t *testing.T, dataDir string, opts ...backendApp.NewOptions) *backendApp.App {
	t.Helper()
	testutil.SeedMigratedDB(t, dataDir)
	var opt backendApp.NewOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	opt.DataDir = dataDir
	opt.Migrate = false
	app, err := backendApp.NewWithOptions(context.Background(), opt)
	if err != nil {
		t.Fatalf("newExternalTestApp failed: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}

func requestJSON(t *testing.T, handler http.Handler, method, path string, payload any, cookies []*http.Cookie, target any) []*http.Cookie {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request payload: %v", err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code >= 300 {
		t.Fatalf("%s %s returned %d: %s", method, path, rec.Code, rec.Body.String())
	}
	if target != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), target); err != nil {
			t.Fatalf("decode %s %s response: %v (%s)", method, path, err, rec.Body.String())
		}
	}
	return rec.Result().Cookies()
}

func requestJSONExpectStatus(t *testing.T, handler http.Handler, method, path string, payload any, cookies []*http.Cookie, expectedStatus int) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request payload: %v", err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != expectedStatus {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, rec.Code, expectedStatus, rec.Body.String())
	}
	return rec
}
