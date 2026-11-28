package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
)

type idTokenKind int

const (
	tokenLiteral idTokenKind = iota
	tokenRand
	tokenUUID
	tokenHash
	tokenLabel
	tokenVariant
	tokenFilename
	tokenYear
	tokenMonth
	tokenDay
	tokenHour
	tokenMinute
	tokenSecond
	tokenDate
	tokenTime
	tokenDateTime
	tokenUnix
	tokenUnixMs
)

type idToken struct {
	kind    idTokenKind
	literal string
	length  int
}

type idTemplate struct {
	tokens    []idToken
	hasRandom bool
}

type idExpandInput struct {
	Label       string
	Variant     string
	Filename    string
	Fingerprint []uint32
	Now         time.Time
	RandReader  io.Reader
}

func compileIDPattern(pattern string) (idTemplate, error) {
	if pattern == "" {
		return idTemplate{}, serrors.New(serrors.CodeInvalidConfig, "id_pattern must not be empty")
	}

	var tmpl idTemplate
	var lit strings.Builder
	flushLit := func() {
		if lit.Len() > 0 {
			tmpl.tokens = append(tmpl.tokens, idToken{kind: tokenLiteral, literal: lit.String()})
			lit.Reset()
		}
	}

	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '{':
			if i+1 < len(pattern) && pattern[i+1] == '{' {
				lit.WriteByte('{')
				i += 2
				continue
			}
			end := strings.IndexByte(pattern[i+1:], '}')
			if end < 0 {
				return idTemplate{}, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unbalanced '{' in id_pattern %q", pattern))
			}
			flushLit()
			expr := pattern[i+1 : i+1+end]
			tok, isRand, err := parsePlaceholder(expr)
			if err != nil {
				return idTemplate{}, err
			}
			if isRand {
				tmpl.hasRandom = true
			}
			tmpl.tokens = append(tmpl.tokens, tok)
			i += end + 2
		case '}':
			if i+1 < len(pattern) && pattern[i+1] == '}' {
				lit.WriteByte('}')
				i += 2
				continue
			}
			return idTemplate{}, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unbalanced '}' in id_pattern %q", pattern))
		default:
			lit.WriteByte(pattern[i])
			i++
		}
	}
	flushLit()

	return tmpl, nil
}

func parsePlaceholder(expr string) (idToken, bool, error) {
	if expr == "" {
		return idToken{}, false, serrors.New(serrors.CodeInvalidConfig, "empty placeholder '{}' in id_pattern")
	}
	name, arg, hasArg := strings.Cut(expr, ":")
	parseLen := func(minVal, maxVal int) (int, error) {
		n, err := strconv.Atoi(arg)
		if err != nil || n < minVal || n > maxVal {
			return 0, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("invalid length %q for placeholder {%s} (must be %d..%d)", arg, name, minVal, maxVal))
		}
		return n, nil
	}

	switch name {
	case "rand":
		n := 32
		if hasArg {
			var err error
			n, err = parseLen(1, 32)
			if err != nil {
				return idToken{}, false, err
			}
		}
		return idToken{kind: tokenRand, length: n}, true, nil
	case "uuid":
		if hasArg {
			return idToken{}, false, serrors.New(serrors.CodeInvalidConfig, "placeholder {uuid} does not accept a length")
		}
		return idToken{kind: tokenUUID}, true, nil
	case "hash":
		n := 16
		if hasArg {
			var err error
			n, err = parseLen(1, 64)
			if err != nil {
				return idToken{}, false, err
			}
		}
		return idToken{kind: tokenHash, length: n}, false, nil
	default:
		if hasArg {
			return idToken{}, false, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("placeholder {%s} does not accept arguments", name))
		}
	}

	switch name {
	case "label":
		return idToken{kind: tokenLabel}, false, nil
	case "variant":
		return idToken{kind: tokenVariant}, false, nil
	case "filename":
		return idToken{kind: tokenFilename}, false, nil
	case "year":
		return idToken{kind: tokenYear}, false, nil
	case "month":
		return idToken{kind: tokenMonth}, false, nil
	case "day":
		return idToken{kind: tokenDay}, false, nil
	case "hour":
		return idToken{kind: tokenHour}, false, nil
	case "minute":
		return idToken{kind: tokenMinute}, false, nil
	case "second":
		return idToken{kind: tokenSecond}, false, nil
	case "date":
		return idToken{kind: tokenDate}, false, nil
	case "time":
		return idToken{kind: tokenTime}, false, nil
	case "datetime":
		return idToken{kind: tokenDateTime}, false, nil
	case "unix":
		return idToken{kind: tokenUnix}, false, nil
	case "unix_ms":
		return idToken{kind: tokenUnixMs}, false, nil
	default:
		return idToken{}, false, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unknown placeholder {%s} in id_pattern", expr))
	}
}

func (t idTemplate) expand(in idExpandInput) (string, error) {
	reader := in.RandReader
	if reader == nil {
		reader = rand.Reader
	}
	utc := in.Now.UTC()

	var out strings.Builder
	var fpHashHex string

	for _, tok := range t.tokens {
		switch tok.kind {
		case tokenLiteral:
			out.WriteString(tok.literal)
		case tokenRand:
			raw := make([]byte, (tok.length+1)/2)
			if _, err := io.ReadFull(reader, raw); err != nil {
				return "", serrors.Wrap(serrors.CodeStoreIO, "failed to read random bytes for ID", err)
			}
			out.WriteString(hex.EncodeToString(raw)[:tok.length])
		case tokenUUID:
			var b [16]byte
			if _, err := io.ReadFull(reader, b[:]); err != nil {
				return "", serrors.Wrap(serrors.CodeStoreIO, "failed to read random bytes for UUID", err)
			}
			b[6] = (b[6] & 0x0f) | 0x40
			b[8] = (b[8] & 0x3f) | 0x80
			out.WriteString(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
		case tokenHash:
			if fpHashHex == "" {
				fpHashHex = fingerprintHashHex(in.Fingerprint)
			}
			out.WriteString(fpHashHex[:tok.length])
		case tokenLabel:
			out.WriteString(slugifyLabel(in.Label))
		case tokenVariant:
			out.WriteString(sanitizeVariantToken(in.Variant))
		case tokenFilename:
			name := in.Filename
			if name == "" {
				name = "buffer"
			}
			out.WriteString(sanitizeFilenameToken(name))
		case tokenYear:
			out.WriteString(fmt.Sprintf("%04d", utc.Year()))
		case tokenMonth:
			out.WriteString(fmt.Sprintf("%02d", int(utc.Month())))
		case tokenDay:
			out.WriteString(fmt.Sprintf("%02d", utc.Day()))
		case tokenHour:
			out.WriteString(fmt.Sprintf("%02d", utc.Hour()))
		case tokenMinute:
			out.WriteString(fmt.Sprintf("%02d", utc.Minute()))
		case tokenSecond:
			out.WriteString(fmt.Sprintf("%02d", utc.Second()))
		case tokenDate:
			out.WriteString(utc.Format("20060102"))
		case tokenTime:
			out.WriteString(utc.Format("150405"))
		case tokenDateTime:
			out.WriteString(utc.Format("20060102T150405Z"))
		case tokenUnix:
			out.WriteString(strconv.FormatInt(utc.Unix(), 10))
		case tokenUnixMs:
			out.WriteString(strconv.FormatInt(utc.UnixMilli(), 10))
		}
	}

	id := out.String()
	if !isValidExpandedID(id) {
		return "", serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("expanded signature ID %q must match ^[A-Za-z0-9._-]{1,128}$", id))
	}
	return id, nil
}

func fingerprintHashHex(fp []uint32) string {
	h := sha256.New()
	var buf [4]byte
	for _, v := range fp {
		binary.LittleEndian.PutUint32(buf[:], v)
		_, _ = h.Write(buf[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func slugifyLabel(label string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range label {
		r = transliterateLatin1(r)
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "unnamed"
	}
	return slug
}

func transliterateLatin1(r rune) rune {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'À', 'Á', 'Â', 'Ã', 'Ä', 'Å':
		return 'a'
	case 'ç', 'Ç':
		return 'c'
	case 'è', 'é', 'ê', 'ë', 'È', 'É', 'Ê', 'Ë':
		return 'e'
	case 'ì', 'í', 'î', 'ï', 'Ì', 'Í', 'Î', 'Ï':
		return 'i'
	case 'ñ', 'Ñ':
		return 'n'
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'Ò', 'Ó', 'Ô', 'Õ', 'Ö':
		return 'o'
	case 'ù', 'ú', 'û', 'ü', 'Ù', 'Ú', 'Û', 'Ü':
		return 'u'
	case 'ý', 'ÿ', 'Ý', 'Ÿ':
		return 'y'
	default:
		return r
	}
}

func sanitizeVariantToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		prevIsColon := i > 0 && s[i-1] == ':'
		switch {
		case c == ':':
			b.WriteByte('-')
		case prevIsColon && c == '+':
			b.WriteByte('p')
		case prevIsColon && c == '-':
			b.WriteByte('m')
		case c == '+':
			b.WriteByte('_')
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_':
			b.WriteByte(c)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func sanitizeFilenameToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func isValidExpandedID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		valid := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !valid {
			return false
		}
	}
	return true
}
