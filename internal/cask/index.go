// Package cask verifies Homebrew metadata and selects supported app distributions.
package cask

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const signedCaskIndexURL = "https://formulae.brew.sh/api/cask.jws.json"
const maxSignedCaskIndexBytes = 64 << 20

// SHA-256 of the SubjectPublicKeyInfo DER: f73fb42960f2948890dfcc9ff2b964dff5d1771269207ff766f642baabcf0cbb.
// Official source: https://github.com/Homebrew/brew/blob/main/Library/Homebrew/api/homebrew-1.pem
const homebrewCaskIndexPublicKeyPEM = `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAyKoOYzp1rhwXISRi61BY
XBEr2PalSK8lEVOL2USy7mpy0OubOlFyujawyQcBcCn+uPOJ/WaK+POhNWcLLoiK
L2m8GViaQm7SMwdLKUXFgKSPHcG/1m6Vu+TNBKTfQqT60PjEYIrn5NW9ZrM0cUhK
REmsbeAMBevdSaW9UwY9iIhprrgovvT8SzKhF8ZOIZKXfJX4VNk0y/7VJYNuGGqH
3npxV7OKd4yTGRGqFcC9kJ84me3thiu0yqlOjASmfWIwIwcfp4j6BEM2LuqKd7yX
h51/O+MTthkuxV36moDKfdgdOFsvlCFkziaYLScCX9lOlmZHtOfJTAOXxTmM7qGr
wTGK0vhvTi8k9dBmH/dccredQBtPOfM/FEdeyakGLoTcDguiBS/4El3I2KtF6B2h
OGoBumR915/cI4drr5yPMduZ7gjs7ZEZnVkeVzic24TfUHpnOYzrhucNJtHMBDj9
6d1Gk82AhtuF9KlusLmCb6qXCWQSp/A4RZpN37E/p9q8rLp/7B/zp8X2TVvecPNy
BdMagdktdEqK7WPlYMcUp56JaOph8vqYoU+oGyCpWoLvcXFb75o4eefuu6Rs5SyM
c9JCCJ0DDFPjCRFnGPkvsKxFCzMFqH1jpWH0RQIrgmNVM5PO84iRH9YJsSPQzpMj
KvK/ZH4YgR9wNkBNagFo7lsCAwEAAQ==
-----END PUBLIC KEY-----`

var caskTokenPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9@+-]*[a-z0-9@+])?$`)

var signedCaskIndexHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// FetchIndex downloads Homebrew's signed bulk Cask index and verifies
// it before returning any token metadata. Call once per user operation; the
// returned map contains each complete Cask object as its original JSON bytes.
func FetchIndex() (map[string]json.RawMessage, error) {
	req, err := http.NewRequest(http.MethodGet, signedCaskIndexURL, nil)
	if err != nil {
		return nil, errors.New("could not download the Homebrew catalog")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := signedCaskIndexHTTPClient.Do(req)
	if err != nil {
		return nil, errors.New("could not download the Homebrew catalog")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("could not download the Homebrew catalog")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSignedCaskIndexBytes+1))
	if err != nil || len(body) > maxSignedCaskIndexBytes {
		return nil, errors.New("could not download the Homebrew catalog")
	}
	index, err := verifySignedCaskIndex(body)
	if err != nil {
		return nil, errors.New("could not verify the Homebrew catalog")
	}
	return index, nil
}

type caskJWS struct {
	Payload    *string `json:"payload"`
	Signatures *[]struct {
		Protected *string `json:"protected"`
		Signature *string `json:"signature"`
		Header    *struct {
			KeyID *string `json:"kid"`
		} `json:"header"`
	} `json:"signatures"`
}

// verifySignedCaskIndex verifies the detached-payload PS512 signature before
// decoding and validating any Cask entries.
func verifySignedCaskIndex(envelope []byte) (map[string]json.RawMessage, error) {
	block, _ := pem.Decode([]byte(homebrewCaskIndexPublicKeyPEM))
	if block == nil {
		return nil, errors.New("invalid pinned public key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid pinned public key")
	}
	publicKey, ok := parsed.(*rsa.PublicKey)
	if !ok || fmt.Sprintf("%x", sha256.Sum256(block.Bytes)) != "f73fb42960f2948890dfcc9ff2b964dff5d1771269207ff766f642baabcf0cbb" {
		return nil, errors.New("invalid pinned public key")
	}
	return verifySignedCaskIndexWithKey(envelope, publicKey)
}

func verifySignedCaskIndexWithKey(envelope []byte, publicKey *rsa.PublicKey) (map[string]json.RawMessage, error) {
	if err := RejectDuplicateJSONKeys(envelope); err != nil {
		return nil, errors.New("invalid JSON envelope")
	}
	var jws caskJWS
	if err := json.Unmarshal(envelope, &jws); err != nil || jws.Payload == nil || jws.Signatures == nil || len(*jws.Signatures) != 1 {
		return nil, errors.New("invalid signed catalog envelope")
	}
	sig := (*jws.Signatures)[0]
	if sig.Protected == nil || sig.Signature == nil || sig.Header == nil || sig.Header.KeyID == nil || *sig.Header.KeyID != "homebrew-1" {
		return nil, errors.New("invalid signed catalog signature")
	}
	protectedBytes, err := base64.RawURLEncoding.Strict().DecodeString(*sig.Protected)
	if err != nil {
		return nil, errors.New("invalid protected header")
	}
	var protected map[string]json.RawMessage
	if err := json.Unmarshal(protectedBytes, &protected); err != nil || len(protected) != 3 {
		return nil, errors.New("invalid protected header")
	}
	var algorithm string
	var b64 bool
	var critical []string
	if json.Unmarshal(protected["alg"], &algorithm) != nil || algorithm != "PS512" ||
		json.Unmarshal(protected["b64"], &b64) != nil || b64 ||
		json.Unmarshal(protected["crit"], &critical) != nil || len(critical) != 1 || critical[0] != "b64" {
		return nil, errors.New("unsupported protected header")
	}
	signature, err := decodeBase64URL(*sig.Signature)
	if err != nil {
		return nil, errors.New("invalid signature encoding")
	}
	message := []byte(*sig.Protected + "." + *jws.Payload)
	digest := sha512.Sum512(message)
	if err := rsa.VerifyPSS(publicKey, crypto.SHA512, digest[:], signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA512}); err != nil {
		return nil, errors.New("signature verification failed")
	}
	if err := RejectDuplicateJSONKeys([]byte(*jws.Payload)); err != nil {
		return nil, errors.New("invalid Cask JSON")
	}
	return parseCaskPayload([]byte(*jws.Payload))
}

// RejectDuplicateJSONKeys requires one JSON value with unique keys in every object.
func RejectDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	if err := consumeJSONValue(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func consumeJSONValue(dec *json.Decoder) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("invalid JSON object key")
			}
			if _, exists := seen[key]; exists {
				return errors.New("duplicate JSON object key")
			}
			seen[key] = struct{}{}
			if err := consumeJSONValue(dec); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') {
			return errors.New("invalid JSON object")
		}
	case '[':
		for dec.More() {
			if err := consumeJSONValue(dec); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim(']') {
			return errors.New("invalid JSON array")
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	return nil
}

func decodeBase64URL(encoded string) ([]byte, error) {
	if decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded); err == nil {
		return decoded, nil
	}
	return base64.URLEncoding.Strict().DecodeString(encoded)
}

func parseCaskPayload(payload []byte) (map[string]json.RawMessage, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(payload, &entries); err != nil || len(entries) == 0 {
		return nil, errors.New("invalid Cask array")
	}
	index := make(map[string]json.RawMessage, len(entries))
	for _, raw := range entries {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return nil, errors.New("invalid Cask entry")
		}
		var token, version, downloadURL string
		if json.Unmarshal(fields["token"], &token) != nil || !caskTokenPattern.MatchString(token) ||
			json.Unmarshal(fields["version"], &version) != nil || strings.TrimSpace(version) == "" ||
			json.Unmarshal(fields["url"], &downloadURL) != nil || strings.TrimSpace(downloadURL) == "" {
			return nil, errors.New("invalid Cask identity")
		}
		if _, duplicate := index[token]; duplicate {
			return nil, fmt.Errorf("duplicate Cask token")
		}
		index[token] = append(json.RawMessage(nil), raw...)
	}
	return index, nil
}

// ValidToken checks the spelling of a Homebrew token.
func ValidToken(token string) bool { return caskTokenPattern.MatchString(token) }
