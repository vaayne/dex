package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const sparkle = "http://www.andymatuschak.org/xml-namespaces/sparkle"

var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

func main() {
	appcast := flag.String("appcast", "", "NSGo appcast XML path")
	dmg := flag.String("dmg", "", "final DMG path")
	tag := flag.String("tag", "", "GitHub release tag")
	publicKey := flag.String("public-key", "", "SUPublicEDKey from Dex.app")
	flag.Parse()
	if *appcast == "" || *dmg == "" || !releaseTag.MatchString(*tag) || *publicKey == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	log.SetFlags(0)
	if err := updateAppcast(*appcast, *dmg, *tag, *publicKey, os.Getenv("NSGO_UPDATES_KEY")); err != nil {
		log.Fatal(err)
	}
}

func updateAppcast(appcast, dmg, tag, publicKey, seed string) error {
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("SUPublicEDKey must be a base64 Ed25519 public key")
	}
	secret, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(secret) != ed25519.SeedSize {
		return errors.New("NSGO_UPDATES_KEY must be a base64 Ed25519 seed")
	}
	// Ed25519 signs the disk image itself, not its SHA-256 digest.
	image, err := os.ReadFile(dmg) // #nosec G304 -- The caller selects the release DMG.
	if err != nil {
		return err
	}
	feed, err := os.ReadFile(appcast) // #nosec G304 -- The caller selects the release appcast.
	if err != nil {
		return err
	}
	updated, err := rewriteAppcast(feed, tag, image, ed25519.NewKeyFromSeed(secret))
	if err != nil {
		return err
	}

	// Verify the staged XML before replacing the original file.
	file, err := os.CreateTemp(filepath.Dir(appcast), ".appcast-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(updated)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	written, err := os.ReadFile(file.Name())
	if err != nil {
		return err
	}
	if err := verifyAppcast(written, image, pub); err != nil {
		return err
	}
	return os.Rename(file.Name(), appcast)
}

func rewriteAppcast(feed []byte, tag string, image []byte, key ed25519.PrivateKey) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(feed))
	var updated bytes.Buffer
	encoder := xml.NewEncoder(&updated)
	var depth int
	var last int64
	var link, enclosure bool
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch node := token.(type) {
		case xml.EndElement:
			depth--
		case xml.StartElement:
			if depth != 3 || node.Name.Space != "" || (node.Name.Local != "link" && node.Name.Local != "enclosure") {
				depth++
				continue
			}
			// Copy other XML verbatim so the namespace and CDATA notes do not change.
			updated.Write(feed[last:start])
			var content string
			switch {
			case node.Name.Local == "link" && !link:
				link = true
				if err := decoder.DecodeElement(&content, &node); err != nil {
					return nil, err
				}
				content, err = retag(content, "/releases/tag/", tag, false)
			case node.Name.Local == "enclosure" && !enclosure:
				enclosure = true
				if err := decoder.Skip(); err != nil {
					return nil, err
				}
				err = updateEnclosure(node.Attr, tag, image, key)
			default:
				return nil, errors.New("expected a single NSGo appcast link and enclosure")
			}
			if err != nil {
				return nil, err
			}
			if err := encoder.EncodeElement(content, node); err != nil {
				return nil, err
			}
			last = decoder.InputOffset()
		}
	}
	if !link || !enclosure {
		return nil, errors.New("appcast is missing its release link or enclosure")
	}
	updated.Write(feed[last:])
	return updated.Bytes(), nil
}

func retag(value, segment, tag string, download bool) (string, error) {
	base, rest, ok := strings.Cut(value, segment)
	oldTag, asset, hasAsset := strings.Cut(rest, "/")
	if !ok || !releaseTag.MatchString(oldTag) || hasAsset != download || (download && asset == "") {
		return "", fmt.Errorf("invalid appcast release URL: %q", value)
	}
	if download {
		return base + segment + tag + "/" + asset, nil
	}
	return base + segment + tag, nil
}

func updateEnclosure(attrs []xml.Attr, tag string, image []byte, key ed25519.PrivateKey) error {
	for i := range attrs {
		attr := &attrs[i]
		if attr.Name.Space == sparkle {
			attr.Name = xml.Name{Local: "sparkle:" + attr.Name.Local}
		}
		switch attr.Name.Local {
		case "url":
			value, err := retag(attr.Value, "/releases/download/", tag, true)
			if err != nil {
				return err
			}
			attr.Value = value
		case "length":
			attr.Value = strconv.Itoa(len(image))
		case "sparkle:sha256":
			attr.Value = fmt.Sprintf("%x", sha256.Sum256(image))
		case "sparkle:edSignature":
			attr.Value = base64.StdEncoding.EncodeToString(ed25519.Sign(key, image))
		}
	}
	return nil
}

func verifyAppcast(feed, image []byte, publicKey ed25519.PublicKey) error {
	var result struct {
		XMLName   xml.Name `xml:"rss"`
		Enclosure struct {
			Signature string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle edSignature,attr"`
		} `xml:"channel>item>enclosure"`
	}
	if err := xml.Unmarshal(feed, &result); err != nil {
		return err
	}
	signature, err := base64.StdEncoding.DecodeString(result.Enclosure.Signature)
	if err != nil || !ed25519.Verify(publicKey, image, signature) {
		return errors.New("appcast signature does not match the final DMG and SUPublicEDKey")
	}
	return nil
}
