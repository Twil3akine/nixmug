package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestVerifySignedCaskIndexWithEphemeralKey(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`[{"token":"discord","version":"0.0.428","url":"https://example.invalid/Discord.dmg","sha256":"abc"},{"token":"google-chrome","version":"latest","url":"https://example.invalid/chrome.dmg","sha256":null}]`)
	envelope := makeTestCaskEnvelope(t, key, payload, 1)
	index, err := verifySignedCaskIndexWithKey(envelope, &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(index) != 2 {
		t.Fatalf("entries=%d, want 2", len(index))
	}
	var chrome struct {
		Version string          `json:"version"`
		SHA     json.RawMessage `json:"sha256"`
	}
	if err := json.Unmarshal(index["google-chrome"], &chrome); err != nil {
		t.Fatal(err)
	}
	if chrome.Version != "latest" || string(chrome.SHA) != "null" {
		t.Fatalf("Chrome entry=%+v", chrome)
	}
}

func TestVerifySignedCaskIndexRejectsTamperingAndAmbiguity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`[{"token":"discord","version":"1","url":"https://example.invalid/a.dmg"}]`)
	good := makeTestCaskEnvelope(t, key, payload, 1)
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(good, &outer); err != nil {
		t.Fatal(err)
	}
	var signatures []json.RawMessage
	if err := json.Unmarshal(outer["signatures"], &signatures); err != nil {
		t.Fatal(err)
	}
	outer["payload"] = json.RawMessage(`"` + string(payload[:len(payload)-1]) + ` "`)
	tampered, _ := json.Marshal(outer)
	if _, err := verifySignedCaskIndexWithKey(tampered, &key.PublicKey); err == nil {
		t.Fatal("tampered payload verified")
	}
	outer["payload"] = json.RawMessage(fmt.Sprintf("%q", string(payload)))
	outer["signatures"], _ = json.Marshal(append(signatures, signatures[0]))
	ambiguous, _ := json.Marshal(outer)
	if _, err := verifySignedCaskIndexWithKey(ambiguous, &key.PublicKey); err == nil {
		t.Fatal("multiple signatures accepted")
	}
}

func TestVerifySignedCaskIndexRejectsMalformedCaskArrays(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, payload string }{
		{"not-array", `{"token":"discord","version":"1","url":"https://example.invalid/a"}`},
		{"not-object", `[null]`},
		{"bad-token", `[{"token":"../discord","version":"1","url":"https://example.invalid/a"}]`},
		{"missing-version", `[{"token":"discord","url":"https://example.invalid/a"}]`},
		{"missing-url", `[{"token":"discord","version":"1"}]`},
		{"duplicate-token", `[{"token":"discord","version":"1","url":"https://example.invalid/a"},{"token":"discord","version":"2","url":"https://example.invalid/b"}]`},
		{"duplicate-key", `[{"token":"discord","token":"attacker","version":"1","url":"https://example.invalid/a"}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := verifySignedCaskIndexWithKey(makeTestCaskEnvelope(t, key, []byte(tc.payload), 1), &key.PublicKey); err == nil {
				t.Fatal("malformed payload accepted")
			}
		})
	}
}

type caskIndexRoundTripper func(*http.Request) (*http.Response, error)

func (f caskIndexRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFetchSignedCaskIndexRejectsRedirectWithoutLeakingLocation(t *testing.T) {
	old := signedCaskIndexHTTPClient
	calls := 0
	signedCaskIndexHTTPClient = &http.Client{Timeout: 2, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }, Transport: caskIndexRoundTripper(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != signedCaskIndexURL {
			t.Fatalf("unexpected endpoint: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"https://cdn.example.invalid/file?token=secret"}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})}
	defer func() { signedCaskIndexHTTPClient = old }()
	_, err := fetchSignedCaskIndex()
	if err == nil || strings.Contains(err.Error(), "secret") || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestVerifyDownloadedHomebrewCatalogWhenFixtureProvided(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("NIXMUG_SIGNED_CASK_FIXTURE"))
	var index map[string]json.RawMessage
	if path == "" && os.Getenv("NIXMUG_LIVE_CASK_TEST") != "1" {
		t.Skip("offline signed catalog fixture not provided")
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		index, err = verifySignedCaskIndex(data)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		var err error
		index, err = fetchSignedCaskIndex()
		if err != nil {
			t.Fatal(err)
		}
	}
	for token, want := range map[string]string{"discord": "0.0.428", "rectangle": "2.0.5", "google-chrome": "159.0.8154.108"} {
		var entry struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(index[token], &entry); err != nil || entry.Version != want {
			t.Fatalf("%s version=%q err=%v", token, entry.Version, err)
		}
		if token == "discord" || token == "rectangle" {
			candidate, err := parseCaskCandidate(index[token], token, "26.2.0")
			if err != nil {
				t.Fatalf("%s candidate: %v", token, err)
			}
			if candidate.Token != token || candidate.Version != want || candidate.SHA256 == "" || !strings.HasSuffix(candidate.BundleName, ".app") {
				t.Fatalf("%s parsed candidate=%+v", token, candidate)
			}
		}
	}
	if len(index) != 7936 {
		t.Fatalf("catalog entries=%d, want 7936", len(index))
	}
}

func makeTestCaskEnvelope(t *testing.T, key *rsa.PrivateKey, payload []byte, signatureCount int) []byte {
	t.Helper()
	protected := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"PS512","b64":false,"crit":["b64"]}`))
	message := []byte(protected + "." + string(payload))
	digest := sha512.Sum512(message)
	signature, err := rsa.SignPSS(rand.Reader, key, crypto.SHA512, digest[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA512})
	if err != nil {
		t.Fatal(err)
	}
	sigText := base64.URLEncoding.EncodeToString(signature)
	sigs := make([]map[string]any, signatureCount)
	for i := range sigs {
		sigs[i] = map[string]any{"protected": protected, "signature": sigText, "header": map[string]string{"kid": "homebrew-1"}}
	}
	data, err := json.Marshal(map[string]any{"payload": string(payload), "signatures": sigs})
	if err != nil {
		t.Fatal(err)
	}
	return data
}
