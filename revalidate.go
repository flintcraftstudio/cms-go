package cms

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RevalidatePath is where the CMS sends revalidate requests: the tenant's
// site URL plus this path. Sites route "POST "+RevalidatePath to
// RevalidateHandler.
const RevalidatePath = "/_cms/revalidate"

// SignatureHeader carries the CMS's signature on a revalidate request:
//
//	X-CMS-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>
//
// The timestamp is signed with the body, so a captured request can't be
// replayed after MaxSignatureAge.
const SignatureHeader = "X-CMS-Signature"

// MaxSignatureAge is how far a signature's timestamp may be from now, in
// either direction (clock skew).
const MaxSignatureAge = 5 * time.Minute

// maxRevalidateBody caps a revalidate request's body. The CMS sends a few
// hundred bytes naming what changed.
const maxRevalidateBody = 64 << 10

// errBadSignature means a revalidate request isn't from the CMS: unsigned,
// malformed, too old, or signed with another secret.
var errBadSignature = errors.New("cms: bad signature")

// RevalidateHandler returns the handler for POST /_cms/revalidate. A
// request signed with secret (the tenant's webhook secret in the CMS)
// marks the cache stale and gets 204. Anything else gets 401, or 413 for
// an oversized body, and changes nothing.
//
// An empty secret refuses every request: a site with no secret configured
// simply refreshes on its TTL.
func (c *Client) RevalidateHandler(secret string) http.Handler {
	key := []byte(strings.TrimSpace(secret))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := readLimited(http.MaxBytesReader(w, r.Body, maxRevalidateBody+1), maxRevalidateBody)
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err := Verify(key, r.Header.Get(SignatureHeader), body, c.now()); err != nil {
			// Don't say why: that only helps someone guessing.
			c.log.InfoContext(r.Context(), "cms: revalidate refused", "error", err)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		c.Revalidate()
		c.log.InfoContext(r.Context(), "cms: revalidated")
		w.WriteHeader(http.StatusNoContent)
	})
}

// Sign returns the SignatureHeader value for body at time t. The CMS's
// webhook does the same in TypeScript; tests and tools use this.
func Sign(secret []byte, body []byte, t time.Time) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac(secret, ts, body))
}

// Verify checks header, a SignatureHeader value, against body and now. The
// error wraps errBadSignature for an empty secret, a malformed header, a
// timestamp outside MaxSignatureAge, or a signature that doesn't match.
func Verify(secret []byte, header string, body []byte, now time.Time) error {
	if len(secret) == 0 {
		return fmt.Errorf("%w: no secret configured", errBadSignature)
	}
	var ts, sig string
	for part := range strings.SplitSeq(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sig == "" {
		return fmt.Errorf("%w: malformed header", errBadSignature)
	}
	if age := now.Sub(time.Unix(unix, 0)); age > MaxSignatureAge || age < -MaxSignatureAge {
		return fmt.Errorf("%w: timestamp off by %s", errBadSignature, age.Round(time.Second))
	}
	got, err := hex.DecodeString(sig)
	if err != nil || !hmac.Equal(got, mac(secret, ts, body)) {
		return fmt.Errorf("%w: mismatch", errBadSignature)
	}
	return nil
}

func mac(secret []byte, ts string, body []byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ts))
	m.Write([]byte("."))
	m.Write(body)
	return m.Sum(nil)
}
