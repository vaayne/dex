package pluginhost

import (
	"testing"
)

func TestUserSignsPluginDataWithACredentialHandle(t *testing.T) {
	t.Parallel()
	// Given a plugin that has one credential.
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := callContext(t.Context(), "example", map[string]string{"token": "key"}, nil)
	// When the plugin signs text and generates a request ID and nonce.
	const script = `globalThis.dexPlugin = { async poll() {
 const c = dex.crypto;
 const data = "The quick brown fox jumps over the lazy dog";
 const signature = await c.hmac("sha256", {credential:"token"}, data);
 const uuid = await c.randomUUID();
 const bytes = await c.randomBytes(12);
 for (const attempt of [()=>c.hmac("sha256",{credential:"other"},data),()=>c.hash("md5",data),()=>c.randomBytes(-1)]) {
   try { await attempt(); return false; } catch {}
 }
 return signature === "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8" &&
   await c.hash("sha1","abc") === "a9993e364706816aba3e25717850c26c9cd0d89d" &&
   (await c.hmac("sha512","local",data)).length === 128 &&
   uuid.length === 36 && uuid[14] === "4" && bytes.length === 16;
 }};`
	raw, err := s.execute(ctx, []byte(script), callPoll, []byte("null"), pollTimeout)
	// Then only supported algorithms, available handles and bounded requests succeed.
	if err != nil || string(raw) != "true" {
		t.Fatalf("crypto result %s, %v", raw, err)
	}
}
