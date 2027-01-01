package aiusage

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSpeechifyChecksAccessWithoutSynthesis(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/audio/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("expected authenticated read of available models")
		}
		_, _ = io.WriteString(w, `{"models":[{"id":"simba-3.5"}]}`)
	}))
	defer srv.Close()

	col := &speechifyCollector{env: directEnv(t.TempDir(), nil, map[string]string{"speechify": "test-key"}), base: srv.URL}
	rep, err := col.Fetch(t.Context())
	if err != nil || rep.State != StateNoData || rep.Plan != "API connected" || rep.Err == "" || len(rep.Windows) != 0 {
		t.Fatalf("Speechify report = %+v, %v", rep, err)
	}
}
