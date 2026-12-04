// Package dedupe derives a stable, offline, secret-free identity for a
// submitted download source. It is used at add time so the same magnet /
// .torrent / ed2k file or the same canonical URL cannot produce two parallel
// tasks. It performs NO network I/O and NEVER returns user-supplied URLs or
// credentials: non-content sources are collapsed to a SHA-256 digest.
package dedupe

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"os"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/asdfgh129/gobitmule/internal/core"
)

// maxInlineTorrent bounds the disk read for a local .torrent path. Anything
// larger is deliberately not hashed at add time; the resolver will reject or
// parse it later through the normal pipeline.
const maxInlineTorrent = 8 << 20

// Key returns a content key such as "bt:<40 hex>" for magnets/torrents and
// "ed2k:<32 hex>" for eD2k links. Sources without a content hash get
// "<kind>:<sha256 of the canonical source>" so passkeys never reach storage.
// An empty key means the input is unusable and should NOT be deduplicated.
func Key(in core.Input) string {
	raw := strings.TrimSpace(in.Raw)
	if raw == "" {
		return ""
	}
	switch in.Kind {
	case core.InputMagnet:
		if k := magnetKey(raw); k != "" {
			return k
		}
	case core.InputED2K:
		if k := ed2kKey(raw); k != "" {
			return k
		}
	case core.InputTorrent:
		if k := torrentKey(raw); k != "" {
			return k
		}
	case core.InputThunder:
		if inner, ok := wrapperURL(raw); ok {
			if nested, err := core.ParseInput(inner); err == nil && nested.Kind != core.InputThunder {
				return Key(nested)
			}
			return digest("url", canonicalURL(inner))
		}
	case core.InputURL, core.InputTelegram, core.InputMetalink:
		return digest("url", canonicalURL(raw))
	}
	return digest(string(in.Kind), raw)
}

func digest(prefix, value string) string {
	sum := sha256.Sum256([]byte(value))
	return prefix + ":" + hex.EncodeToString(sum[:])
}

// magnetKey ignores dn=, xl=, tr= and parameter order: they change the
// display name / trackers but not the torrent identity.
func magnetKey(raw string) string {
	if m, err := metainfo.ParseMagnetUri(raw); err == nil {
		if h := hex.EncodeToString(m.InfoHash[:]); h != "" && h != strings.Repeat("0", 40) {
			return "bt:" + h
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		if !strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
			continue
		}
		v := strings.TrimSpace(xt[len("urn:btih:"):])
		if len(v) == 40 {
			if _, err := hex.DecodeString(v); err == nil {
				return "bt:" + strings.ToLower(v)
			}
		}
		if len(v) == 32 {
			if b, err := base32Decode(v); err == nil {
				return "bt:" + hex.EncodeToString(b)
			}
		}
	}
	return ""
}

func base32Decode(v string) ([]byte, error) {
	// Go's base32 decoder requires canonical padding; magnet links commonly
	// omit it. Restore padding in multiples of 8 before decoding.
	upper := strings.ToUpper(strings.TrimRight(v, "="))
	if pad := len(upper) % 8; pad != 0 {
		upper += strings.Repeat("=", 8-pad)
	}
	return base32.StdEncoding.DecodeString(upper)
}

func ed2kKey(raw string) string {
	parts := strings.Split(raw, "|")
	if len(parts) < 5 || !strings.EqualFold(strings.TrimSpace(parts[1]), "file") {
		return ""
	}
	h := strings.ToLower(strings.TrimSpace(parts[4]))
	if len(h) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(h); err != nil {
		return ""
	}
	return "ed2k:" + h
}

func torrentKey(raw string) string {
	b, ok := torrentBytes(raw)
	if !ok {
		return ""
	}
	mi, err := metainfo.Load(bytes.NewReader(b))
	if err != nil {
		return ""
	}
	return "bt:" + hex.EncodeToString(mi.HashInfoBytes().Bytes())
}

// torrentBytes mirrors resolve.decodeTorrentBytes for the offline forms;
// remote .torrent URLs are left alone (the resolver rejects them explicitly).
func torrentBytes(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "http://") ||
		strings.HasPrefix(strings.ToLower(s), "https://") ||
		strings.HasPrefix(strings.ToLower(s), "magnet:") {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil && len(b) > 0 && b[0] == 'd' {
			return b, true
		}
	}
	if s[0] == 'd' {
		return []byte(s), true
	}
	if len(s) > 4096 {
		return nil, false
	}
	st, err := os.Stat(s)
	if err != nil || st.Size() <= 0 || st.Size() > maxInlineTorrent {
		return nil, false
	}
	b, err := os.ReadFile(s)
	if err != nil || len(b) == 0 || b[0] != 'd' {
		return nil, false
	}
	return b, true
}

// canonicalURL removes transport-irrelevant differences: case, default port,
// userinfo, fragment and query order. The result is only ever hashed.
func canonicalURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.User = nil
	u.Fragment = ""
	u.RawFragment = ""
	u.ForceQuery = false
	if h := u.Host; h != "" {
		if i := strings.LastIndexByte(h, ':'); i >= 0 {
			port := h[i+1:]
			if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
				u.Host = h[:i]
			}
		}
	}
	// u.Query().Encode() sorts keys and normalises escaping.
	if u.RawQuery != "" {
		u.RawQuery = u.Query().Encode()
	}
	return u.String()
}

// wrapperURL decodes thunder/flashget/qqdl to the inner link, with the same
// loose base64 handling as the wrapper resolver.
func wrapperURL(raw string) (string, bool) {
	scheme := strings.ToLower(core.SchemeOf(raw))
	if scheme != "thunder" && scheme != "flashget" && scheme != "qqdl" {
		return "", false
	}
	if len(raw) <= len(scheme)+3 {
		return "", false
	}
	payload := strings.TrimSpace(raw[len(scheme)+3:])
	if scheme == "flashget" {
		if i := strings.IndexByte(payload, '&'); i >= 0 {
			payload = payload[:i]
		}
	}
	b, err := decodeBase64Loose(payload)
	if err != nil || len(b) == 0 || len(b) > 8192 {
		return "", false
	}
	inner := strings.TrimSpace(string(b))
	if strings.ContainsAny(inner, "\x00\r\n\t") {
		return "", false
	}
	const tag = "[FLASHGET]"
	switch scheme {
	case "thunder":
		if len(inner) <= 4 || !strings.HasPrefix(inner, "AA") || !strings.HasSuffix(inner, "ZZ") {
			return "", false
		}
		return inner[2 : len(inner)-2], true
	case "flashget":
		if len(inner) <= 2*len(tag) || !strings.HasPrefix(inner, tag) || !strings.HasSuffix(inner, tag) {
			return "", false
		}
		return inner[len(tag) : len(inner)-len(tag)], true
	default: // qqdl
		if len(inner) > 4 && strings.HasPrefix(inner, "AA") && strings.HasSuffix(inner, "ZZ") {
			inner = inner[2 : len(inner)-2]
		}
		return inner, true
	}
}

func decodeBase64Loose(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, s)
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	candidates := []string{s}
	if strings.HasSuffix(s, "/") {
		candidates = append(candidates, strings.TrimRight(s, "/"))
	}
	var err error
	for _, c := range candidates {
		for _, enc := range encodings {
			var b []byte
			b, err = enc.DecodeString(c)
			if err == nil {
				return b, nil
			}
		}
	}
	return nil, err
}
