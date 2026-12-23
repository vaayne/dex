package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- Required for providers that sign webhook payloads with HMAC-SHA1.
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash"
	"uuid"
)

func pluginHash(algo string) (func() hash.Hash, error) {
	switch algo {
	case "sha1":
		return sha1.New, nil
	case "sha256":
		return sha256.New, nil
	case "sha512":
		return sha512.New, nil
	default:
		return nil, errors.New("expected sha1, sha256 or sha512")
	}
}

func hashText(_ context.Context, a struct{ Algo, Data string }) (string, error) {
	newHash, err := pluginHash(a.Algo)
	if err != nil {
		return "", err
	}
	h := newHash()
	h.Write([]byte(a.Data))
	return hex.EncodeToString(h.Sum(nil)), nil
}

type hmacRequest struct {
	Algo, Data string
	Key        *string
	Credential *string
}

func signText(ctx context.Context, a hmacRequest) (string, error) {
	newHash, err := pluginHash(a.Algo)
	if err != nil {
		return "", err
	}
	var key string
	switch {
	case a.Key != nil && a.Credential == nil:
		key = *a.Key
	case a.Key == nil && a.Credential != nil:
		info, _ := ctx.Value(callContextKey{}).(callInfo)
		key = info.credentials[*a.Credential]
		if key == "" {
			return "", errors.New("credential unavailable")
		}
	default:
		return "", errors.New("supply one key or credential handle")
	}
	mac := hmac.New(newHash, []byte(key))
	mac.Write([]byte(a.Data))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func randomID(context.Context, struct{}) (string, error) { return uuid.NewV4().String(), nil }

func randomBytes(_ context.Context, a struct{ N int }) (string, error) {
	if a.N < 1 || a.N > 65536 {
		return "", errors.New("request 1 to 65536 random bytes")
	}
	b := make([]byte, a.N)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b), nil
}
