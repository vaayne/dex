package remote

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestDaemonHTTP(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, err := Start(ctx, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fs, err := NewEnvironment(c, "temp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if c.info["exe"] == nil {
		t.Skip("daemon does not advertise an executable")
	}
	tr, err := fs.OpenHTTP(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	data := bytes.Repeat([]byte{0, 255, 42}, 800000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Reflected", r.Header.Get("X-Sent"))
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	client := http.Client{Transport: tr}
	for _, early := range []bool{true, false} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Sent", "ok")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if early {
			_ = res.Body.Close()
			continue
		}
		got, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || !bytes.Equal(got, data) || res.Header.Get("X-Reflected") != "ok" {
			t.Fatalf("body %d header %v error %v", len(got), res.Header, err)
		}
	}
}
