//go:build dex_e2e

package main

import (
	"net/http"
	"net/http/httptest"
)

// Keep the browser flow on the real Dex API. Only the platform endpoints are fake.
func testTelegramAPI() (string, func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bot456:browserFixture/getMe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":456,"username":"DexManagerBot","is_bot":true,"can_manage_bots":true}}`))
	})
	mux.HandleFunc("POST /bot457:channelFixture/getMe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":457,"username":"DexChannelBot","is_bot":true}}`))
	})
	mux.HandleFunc("POST /bot459:relayFixture/getMe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":459,"username":"DexRelayBot","is_bot":true}}`))
	})
	mux.HandleFunc("POST /bot458:pairingFixture/getMe", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":458,"username":"DexPairingBot","is_bot":true}}`))
	})
	mux.HandleFunc("POST /oauth/v1/app/registration", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("action") == "begin" {
			_, _ = w.Write([]byte(`{"device_code":"test","verification_uri_complete":"https://example.invalid/register","interval":5,"expires_in":300}`))
			return
		}
		_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
	})
	mux.HandleFunc("POST /ilink/bot/get_bot_qrcode", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"qrcode":"test","qrcode_img_content":"https://example.invalid/wechat"}`))
	})
	mux.HandleFunc("GET /ilink/bot/get_qrcode_status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"need_verifycode"}`))
	})
	emptyUpdates := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
	}
	mux.HandleFunc("POST /bot456:browserFixture/getUpdates", emptyUpdates)
	mux.HandleFunc("POST /bot457:channelFixture/getUpdates", emptyUpdates)
	mux.HandleFunc("POST /bot458:pairingFixture/getUpdates", emptyUpdates)
	mux.HandleFunc("POST /bot459:relayFixture/getUpdates", emptyUpdates)
	server := httptest.NewServer(mux)
	return server.URL, server.Close
}
