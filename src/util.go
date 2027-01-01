package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

type AppError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Message
}

func errf(code, format string, args ...any) *AppError {
	return &AppError{Code: code, Message: fmt.Sprintf(format, args...)}
}

const (
	ErrNotFound            = "NOT_FOUND"
	ErrConflict            = "CONFLICT"
	ErrInvalidPath         = "INVALID_PATH"
	ErrForbidden           = "FORBIDDEN"
	ErrPayloadTooLarge     = "PAYLOAD_TOO_LARGE"
	ErrAmbiguousTarget     = "AMBIGUOUS_TARGET"
	ErrIdempotencyConflict = "IDEMPOTENCY_CONFLICT"
	ErrUnsupportedFileType = "UNSUPPORTED_FILE_TYPE"
	ErrValidationFailed    = "VALIDATION_FAILED"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func shanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil || loc == nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}

func shanghaiNow(now time.Time) time.Time {
	return now.In(shanghaiLocation())
}

func shanghaiTimeString(now time.Time) string {
	return shanghaiNow(now).Format("2006-01-02 15:04:05 +08:00")
}

func formatAuditTime(now time.Time) string {
	return shanghaiNow(now).Format(time.RFC3339)
}

func normalizeFullwidthLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0xFF01 && r <= 0xFF5E {
			r = r - 0xFEE0
		} else if r == 0x3000 {
			r = ' '
		}
		b.WriteRune(toLowerRune(r))
	}
	return b.String()
}

func toLowerRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	if r >= 0xC0 && r <= 0xDE && r != 0xD7 {
		return r + 0x20
	}
	if r >= 0x391 && r <= 0x3AB && r != 0x3A2 {
		return r + 0x20
	}
	if r >= 0x410 && r <= 0x42F {
		return r + 0x20
	}
	return r
}

func normalizeNFC(s string) string {
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	for _, r := range runes {
		if len(out) > 0 && isCombiningMark(r) {
			if composed, ok := composeRune(out[len(out)-1], r); ok {
				out[len(out)-1] = composed
				continue
			}
		}
		if len(out) > 0 && isHangulJamoV(r) && isHangulL(out[len(out)-1]) {
			l := out[len(out)-1]
			out[len(out)-1] = 0xAC00 + ((l-0x1100)*21+(r-0x1161))*28
			continue
		}
		if len(out) > 0 && isHangulT(r) && hangulSyllable(out[len(out)-1]) {
			last := out[len(out)-1]
			if (last-0xAC00)%28 == 0 {
				out[len(out)-1] = last + (r - 0x11A7)
				continue
			}
		}
		out = append(out, r)
	}
	return string(out)
}

func isCombiningMark(r rune) bool {
	return (r >= 0x0300 && r <= 0x036F) || (r >= 0x1AB0 && r <= 0x1AFF) || (r >= 0x20D0 && r <= 0x20FF)
}

func isHangulL(r rune) bool      { return r >= 0x1100 && r <= 0x1112 }
func isHangulJamoV(r rune) bool  { return r >= 0x1161 && r <= 0x1175 }
func isHangulT(r rune) bool      { return r >= 0x11A8 && r <= 0x11C2 }
func hangulSyllable(r rune) bool { return r >= 0xAC00 && r <= 0xD7A3 }

var composeTable = map[[2]rune]rune{
	{'A', 0x300}: 'À', {'E', 0x300}: 'È', {'I', 0x300}: 'Ì', {'O', 0x300}: 'Ò', {'U', 0x300}: 'Ù',
	{'a', 0x300}: 'à', {'e', 0x300}: 'è', {'i', 0x300}: 'ì', {'o', 0x300}: 'ò', {'u', 0x300}: 'ù',
	{'A', 0x301}: 'Á', {'C', 0x301}: 'Ć', {'E', 0x301}: 'É', {'I', 0x301}: 'Í', {'L', 0x301}: 'Ĺ',
	{'N', 0x301}: 'Ń', {'O', 0x301}: 'Ó', {'R', 0x301}: 'Ŕ', {'S', 0x301}: 'Ś', {'U', 0x301}: 'Ú',
	{'Y', 0x301}: 'Ý', {'Z', 0x301}: 'Ź',
	{'a', 0x301}: 'á', {'c', 0x301}: 'ć', {'e', 0x301}: 'é', {'i', 0x301}: 'í', {'l', 0x301}: 'ĺ',
	{'n', 0x301}: 'ń', {'o', 0x301}: 'ó', {'r', 0x301}: 'ŕ', {'s', 0x301}: 'ś', {'u', 0x301}: 'ú',
	{'y', 0x301}: 'ý', {'z', 0x301}: 'ź', {'g', 0x301}: 'ǵ',
	{'A', 0x302}: 'Â', {'C', 0x302}: 'Ĉ', {'E', 0x302}: 'Ê', {'G', 0x302}: 'Ĝ', {'H', 0x302}: 'Ĥ',
	{'I', 0x302}: 'Î', {'J', 0x302}: 'Ĵ', {'O', 0x302}: 'Ô', {'S', 0x302}: 'Ŝ', {'U', 0x302}: 'Û',
	{'W', 0x302}: 'Ŵ', {'Y', 0x302}: 'Ŷ', {'Z', 0x302}: 'Ẑ',
	{'a', 0x302}: 'â', {'c', 0x302}: 'ĉ', {'e', 0x302}: 'ê', {'g', 0x302}: 'ĝ', {'h', 0x302}: 'ĥ',
	{'i', 0x302}: 'î', {'j', 0x302}: 'ĵ', {'o', 0x302}: 'ô', {'s', 0x302}: 'ŝ', {'u', 0x302}: 'û',
	{'w', 0x302}: 'ŵ', {'y', 0x302}: 'ŷ', {'z', 0x302}: 'ẑ',
	{'A', 0x303}: 'Ã', {'N', 0x303}: 'Ñ', {'O', 0x303}: 'Õ',
	{'a', 0x303}: 'ã', {'n', 0x303}: 'ñ', {'o', 0x303}: 'õ',
	{'A', 0x304}: 'Ā', {'a', 0x304}: 'ā', {'E', 0x304}: 'Ē', {'e', 0x304}: 'ē', {'I', 0x304}: 'Ī',
	{'i', 0x304}: 'ī', {'O', 0x304}: 'Ō', {'o', 0x304}: 'ō', {'U', 0x304}: 'Ū', {'u', 0x304}: 'ū',
	{'A', 0x306}: 'Ă', {'a', 0x306}: 'ă', {'G', 0x306}: 'Ğ', {'g', 0x306}: 'ğ', {'U', 0x306}: 'Ŭ', {'u', 0x306}: 'ŭ',
	{'A', 0x307}: 'Ȧ', {'a', 0x307}: 'ȧ', {'E', 0x307}: 'Ė', {'e', 0x307}: 'ė', {'O', 0x307}: 'Ȯ', {'o', 0x307}: 'ȯ',
	{'C', 0x30C}: 'Č', {'c', 0x30C}: 'č', {'D', 0x30C}: 'Ď', {'d', 0x30C}: 'ď', {'E', 0x30C}: 'Ě',
	{'e', 0x30C}: 'ě', {'N', 0x30C}: 'Ň', {'n', 0x30C}: 'ň', {'R', 0x30C}: 'Ř', {'r', 0x30C}: 'ř',
	{'S', 0x30C}: 'Š', {'s', 0x30C}: 'š', {'T', 0x30C}: 'Ť', {'t', 0x30C}: 'ť', {'Z', 0x30C}: 'Ž', {'z', 0x30C}: 'ž',
	{'A', 0x308}: 'Ä', {'E', 0x308}: 'Ë', {'I', 0x308}: 'Ï', {'O', 0x308}: 'Ö', {'U', 0x308}: 'Ü', {'Y', 0x308}: 'Ÿ',
	{'a', 0x308}: 'ä', {'e', 0x308}: 'ë', {'i', 0x308}: 'ï', {'o', 0x308}: 'ö', {'u', 0x308}: 'ü', {'y', 0x308}: 'ÿ',
	{'A', 0x30A}: 'Å', {'a', 0x30A}: 'å', {'U', 0x30A}: 'Ů', {'u', 0x30A}: 'ů',
	{'C', 0x327}: 'Ç', {'c', 0x327}: 'ç', {'S', 0x327}: 'Ş', {'s', 0x327}: 'ş', {'T', 0x327}: 'Ţ', {'t', 0x327}: 'ţ',
	{'A', 0x328}: 'Ą', {'a', 0x328}: 'ą', {'E', 0x328}: 'Ę', {'e', 0x328}: 'ę',
	{'O', 0x30B}: 'Ő', {'o', 0x30B}: 'ő', {'U', 0x30B}: 'Ű', {'u', 0x30B}: 'ű',
	{'O', 0x31B}: 'Ơ', {'o', 0x31B}: 'ơ', {'U', 0x31B}: 'Ư', {'u', 0x31B}: 'ư',
	{'ß', 0x307}: 'ẞ',
}

func composeRune(base, mark rune) (rune, bool) {
	if r, ok := composeTable[[2]rune{base, mark}]; ok {
		return r, true
	}
	return 0, false
}
