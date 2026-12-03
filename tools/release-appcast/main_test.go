package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserCanDownloadVerifiedCandidate(t *testing.T) {
	t.Parallel()

	// Given an NSGo feed and a disk image with new bytes.
	const feed = `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel><title>Dex</title><item>
    <link>https://github.com/recally-io/dex/releases/tag/v0.21.0</link>
    <description><![CDATA[<p>Notes & <enclosure/></p>]]></description>
    <sparkle:version>42</sparkle:version>
    <sparkle:shortVersionString>0.21.0</sparkle:shortVersionString>
    <enclosure url="https://github.com/recally-io/dex/releases/download/v0.21.0/dex-0.21.0-macos-arm64.dmg" length="3" type="application/octet-stream" sparkle:os="macos" sparkle:version="42" sparkle:shortVersionString="0.21.0" sparkle:sha256="old" sparkle:edSignature="old"/>
  </item></channel>
</rss>`
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	appcast := filepath.Join(dir, "appcast.xml")
	dmg := filepath.Join(dir, "dex-0.21.0-macos-arm64.dmg")
	image := []byte("new disk image")
	if err := os.WriteFile(appcast, []byte(feed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dmg, image, 0o600); err != nil {
		t.Fatal(err)
	}

	// When the candidate is ready for publication.
	const tag = "v0.21.0-rc.1"
	if err := updateAppcast(appcast, dmg, tag, base64.StdEncoding.EncodeToString(publicKey), base64.StdEncoding.EncodeToString(privateKey.Seed())); err != nil {
		t.Fatal(err)
	}

	// Then the feed points to this candidate and verifies only the final disk image.
	updated, err := os.ReadFile(appcast)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<link>https://github.com/recally-io/dex/releases/tag/" + tag + "</link>",
		`url="https://github.com/recally-io/dex/releases/download/` + tag + `/dex-0.21.0-macos-arm64.dmg"`,
		fmt.Sprintf(`length="%d"`, len(image)),
		fmt.Sprintf(`sparkle:sha256="%x"`, sha256.Sum256(image)),
		`sparkle:version="42"`,
		`<sparkle:shortVersionString>0.21.0</sparkle:shortVersionString>`,
		`<![CDATA[<p>Notes & <enclosure/></p>]]>`,
	} {
		if !strings.Contains(string(updated), want) {
			t.Errorf("appcast does not contain %s", want)
		}
	}
	if err := verifyAppcast(updated, image, publicKey); err != nil {
		t.Fatal(err)
	}
	image[0] ^= 1
	if err := verifyAppcast(updated, image, publicKey); err == nil {
		t.Fatal("appcast accepted a disk image with one byte changed")
	}
}
