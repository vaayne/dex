package engine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/recally-io/dex/internal/acpproc/acptest"
)

func TestUserReadsAcpProviderQuota(t *testing.T) {
	t.Parallel()
	const quotaHello = `"result":{"protocolVersion":2,"capabilities":{"session":{},"quota":{}}}`
	// quotaReply answers the third request after Probe has answered initialize and session/new.
	quotaReply := func(reply string) string {
		return acptest.Probe(quotaHello, `"result":{"sessionId":"probe"}`) + `IFS= read -r request
case "$request" in *'"method":"quota/status"'*) ;; *) exit 1 ;; esac
request_id=3
response '` + reply + `'
`
	}
	pct := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		name, binary, script string
		want                 ACPQuota
		wantErr              string
	}{
		{
			name:   "CLI with the ACP quota capability",
			binary: "fixture",
			script: quotaReply(`"result":{"pools":[{"poolId":"plan","label":"Plan usage","state":"available","meters":[{"meterId":"five_hour","label":"5-hour limit","usedPercent":28,"window":"PT5H","resetsAt":"2026-12-13T19:20:00Z"}]},{"poolId":"credits","meters":[{"meterId":"balance","unit":"credits","remaining":62500}]},{"poolId":"extra","state":"unavailable"}]}`),
			want: ACPQuota{Supported: true, Pools: []ACPQuotaPool{
				{PoolID: "plan", Label: "Plan usage", State: "available", Meters: []ACPQuotaMeter{{MeterID: "five_hour", Label: "5-hour limit", UsedPercent: pct(28), Window: "PT5H", ResetsAt: "2026-12-13T19:20:00Z"}}},
				{PoolID: "credits", Meters: []ACPQuotaMeter{{MeterID: "balance", Unit: "credits", Remaining: pct(62500)}}},
				{PoolID: "extra", State: "unavailable", Meters: []ACPQuotaMeter{}},
			}},
		},
		{
			name:   "CLI without the ACP quota capability",
			binary: "fixture",
			script: acptest.Probe(acptest.V2, ""),
			want:   ACPQuota{Pools: []ACPQuotaPool{}},
		},
		{
			name:    "CLI that needs a login",
			binary:  "fixture",
			script:  quotaReply(`"error":{"code":-32000,"message":"private login detail"}`),
			wantErr: acpLoginRequired,
		},
		{
			name:   "Antigravity usage command",
			binary: "agy",
			script: acptest.Shell(`[ "$*" = "usage --json" ] || exit 1
reply '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-14T06:26:06Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","disabled":true,"remaining_fraction":1}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.875}]}]}}}'
`),
			want: ACPQuota{Supported: true, Pools: []ACPQuotaPool{
				{PoolID: "Gemini Models", Label: "Gemini Models", State: "exhausted", Meters: []ACPQuotaMeter{{MeterID: "gemini-weekly", Label: "Weekly Limit", UsedPercent: pct(100), Window: "P7D", ResetsAt: "2026-12-14T06:26:06Z", Status: "exceeded"}}},
				{PoolID: "Claude and GPT models", Label: "Claude and GPT models", State: "available", Meters: []ACPQuotaMeter{{MeterID: "3p-5h", Label: "Five Hour Limit", UsedPercent: pct(12.5), Window: "PT5H", Status: "ok"}}},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a saved ACP provider whose CLI reports quota in its own way.
			program := filepath.Join(t.TempDir(), tc.binary)
			if err := os.WriteFile(program, []byte(tc.script), 0o700); err != nil {
				t.Fatal(err)
			}
			catalog := newCatalog(false, "")
			t.Cleanup(func() { _ = catalog.Close() })
			op, err := catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: "cli", API: "acp", Command: program, Args: "acp"}})
			if err != nil {
				t.Fatal(err)
			}
			// Model discovery can fail for the usage-only fixture. Only the quota matters here.
			if _, err := op.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}

			// When the Owner reads the quota of the provider.
			got, err := catalog.ACPQuota(t.Context(), "cli")

			// Then Dex shows the quota, an unsupported state, or a readable failure.
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("quota error = %v; want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("quota: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("quota = %+v\nwant  %+v", got, tc.want)
			}
		})
	}

	t.Run("unknown provider", func(t *testing.T) {
		t.Parallel()
		catalog := newCatalog(false, "")
		t.Cleanup(func() { _ = catalog.Close() })
		if _, err := catalog.ACPQuota(t.Context(), "missing"); !errors.Is(err, ErrNoAcpProvider) {
			t.Fatalf("quota of a missing provider: %v; want ErrNoAcpProvider", err)
		}
	})
}
