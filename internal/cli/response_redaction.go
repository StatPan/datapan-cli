package cli

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/StatPan/datapan-cli/internal/datago"
)

type keyFilter struct {
	key   string
	count int
}

func newKeyFilter(key string) *keyFilter { return &keyFilter{key: normalizedKeyText(key)} }

// Reduce completed escapes on a byte stack. Each reduction shortens the stack,
// including when it completes another escape. Literal '+' is never a space.
// The comparison buffer is never emitted as response data.
func normalizedKeyText(s string) string {
	return decodeKeyText(s, nil)
}

// ends maps each decoded byte to the exclusive end of its original spelling.
func decodeKeyText(s string, ends []int) string {
	if !strings.ContainsAny(s, `%\&`) {
		return s
	}
	buf := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		buf = append(buf, s[i])
		if ends != nil {
			ends[len(buf)-1] = i + 1
		}
		for {
			n := len(buf)
			var start int
			buf, start = reduceKeyEscape(buf)
			if len(buf) == n {
				break
			}
			if ends != nil {
				for j := start; j < len(buf); j++ {
					ends[j] = i + 1
				}
			}
		}
	}
	return string(buf)
}

func reduceKeyEscape(b []byte) ([]byte, int) {
	n := len(b)
	if n >= 3 && b[n-3] == '%' {
		if v, err := strconv.ParseUint(string(b[n-2:]), 16, 8); err == nil {
			return append(b[:n-3], byte(v)), n - 3
		}
	}
	if n >= 2 && b[n-2] == '\\' {
		if i := strings.IndexByte(`"\/bfnrt`, b[n-1]); i >= 0 {
			return append(b[:n-2], "\"\\/\b\f\n\r\t"[i]), n - 2
		}
	}
	if n >= 6 && b[n-6] == '\\' && b[n-5] == 'u' {
		v, err := strconv.ParseUint(string(b[n-4:]), 16, 16)
		if err != nil {
			return b, n
		}
		r := rune(v)
		if !utf16.IsSurrogate(r) {
			return utf8.AppendRune(b[:n-6], r), n - 6
		}
		if n >= 12 && b[n-12] == '\\' && b[n-11] == 'u' {
			hi, err := strconv.ParseUint(string(b[n-10:n-6]), 16, 16)
			if pair := utf16.DecodeRune(rune(hi), r); err == nil && pair != utf8.RuneError {
				return utf8.AppendRune(b[:n-12], pair), n - 12
			}
		}
	}
	if b[n-1] == ';' {
		// Only scan the current reference, not all preceding text.
		i := n - 2
		for i >= 0 && b[i] != '&' && b[i] != ';' {
			i--
		}
		if i >= 0 && b[i] == '&' {
			if r, ok := xmlReference(string(b[i+1 : n-1])); ok {
				return utf8.AppendRune(b[:i], r), i
			}
		}
	}
	return b, n
}

func xmlReference(name string) (rune, bool) {
	switch name {
	case "amp":
		return '&', true
	case "lt":
		return '<', true
	case "gt":
		return '>', true
	case "quot":
		return '"', true
	case "apos":
		return '\'', true
	}
	if !strings.HasPrefix(name, "#") {
		return 0, false
	}
	digits, base := name[1:], 10
	if strings.HasPrefix(digits, "x") {
		digits, base = digits[1:], 16
	}
	v, err := strconv.ParseUint(digits, base, 32)
	return rune(v), err == nil && utf8.ValidRune(rune(v))
}

func (f *keyFilter) contains(s string) bool {
	return f.key != "" && f.match(normalizedKeyText(s), 0) >= 0
}

func (f *keyFilter) match(s string, from int) int {
	for from < len(s) {
		pos := strings.Index(s[from:], f.key)
		if pos < 0 {
			break
		}
		pos += from
		if utf8.RuneCountInString(f.key) >= 16 {
			return pos
		}
		left, _ := utf8.DecodeLastRuneInString(s[:pos])
		right, _ := utf8.DecodeRuneInString(s[pos+len(f.key):])
		if !unicode.IsLetter(left) && !unicode.IsDigit(left) && !unicode.IsLetter(right) && !unicode.IsDigit(right) {
			return pos
		}
		from = pos + 1
	}
	return -1
}

func (f *keyFilter) text(s string) string {
	if f.key == "" {
		return s
	}
	normal := normalizedKeyText(s)
	pos := f.match(normal, 0)
	if pos < 0 {
		return s
	}
	var ends []int
	if normal != s {
		ends = make([]int, len(s))
		decodeKeyText(s, ends)
	}
	var out strings.Builder
	last := 0
	for pos >= 0 {
		end := pos + len(f.key)
		startRaw, endRaw := pos, end
		if ends != nil {
			if pos > 0 {
				startRaw = ends[pos-1]
			}
			endRaw = ends[end-1]
			if normalizedKeyText(s[startRaw:endRaw]) != f.key {
				f.count++
				return "REDACTED"
			}
		}
		out.WriteString(s[last:startRaw])
		out.WriteString("REDACTED")
		f.count++
		last = endRaw
		pos = f.match(normal, end)
	}
	out.WriteString(s[last:])
	return out.String()
}

func redactCredentialText(s, key string) string { return newKeyFilter(key).text(s) }

// Edit only string tokens, not the decoded document: preserve numbers, duplicate
// names, whitespace, and unrelated values containing a partial match.
func (f *keyFilter) jsonBody(s string) string {
	var out strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		start := i
		for i++; s[i] != '"'; i++ {
			if s[i] == '\\' {
				i++
			}
		}
		raw := s[start : i+1]
		value := raw[1 : len(raw)-1]
		if strings.Contains(value, `\`) {
			_ = json.Unmarshal([]byte(raw), &value)
		}
		replacement := f.text(value)
		if replacement != value {
			out.WriteString(s[last:start])
			enc, _ := json.Marshal(replacement)
			out.Write(enc)
			last = i + 1
		}
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

// Never emit a clean declaration unless the exact bytes going to both sinks
// have been checked. A collision outside provider fields fails closed.
func checkedReceipt(report any, key string) ([]byte, error) {
	data, err := jsonIndentedBytes(report)
	if err != nil {
		return nil, err
	}
	f := newKeyFilter(key)
	if f.contains(string(data)) {
		return nil, errors.New("인증키가 남아 있어 영수증 출력을 중단했습니다")
	}
	return data, nil
}

func printRedactions(w io.Writer, n int) {
	if n > 0 {
		fmt.Fprintf(w, "인증키 가림: %d건\n", n)
	}
}

func redactResponseEnvelope(e datago.ResponseEnvelope, key string) (datago.ResponseEnvelope, error) {
	f := newKeyFilter(key)
	if f.key == "" {
		return e, nil
	}
	unsafeBody := errors.New("응답 형식에서 인증키를 안전하게 가릴 수 없어 출력과 저장을 중단했습니다")
	switch {
	case !utf8.ValidString(e.Body) || strings.IndexByte(e.Body, 0) >= 0 || strings.HasPrefix(strings.ToLower(e.ContentType), "application/octet-stream"):
		return datago.ResponseEnvelope{}, unsafeBody
	case json.Valid([]byte(e.Body)):
		e.Body = f.jsonBody(e.Body)
		if f.contains(e.Body) {
			return datago.ResponseEnvelope{}, unsafeBody
		}
	case strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(e.Body, "\ufeff")), "<"):
		var safe bool
		e.Body, safe = f.xmlBody(e.Body)
		if !safe {
			return datago.ResponseEnvelope{}, unsafeBody
		}
	default:
		e.Body = f.text(e.Body)
		// Same fail-closed check as JSON: never emit a body that still holds the key.
		if f.contains(e.Body) {
			return datago.ResponseEnvelope{}, unsafeBody
		}
	}
	e.ContentType = f.text(e.ContentType)
	e.URL = f.text(e.URL)
	e.Message = f.text(e.Message)
	e.Provider = f.text(e.Provider)
	e.Dataset = f.text(e.Dataset)
	e.Operation = f.text(e.Operation)
	e.SemanticStatus = f.text(e.SemanticStatus)
	e.ProviderStatus = f.providerStatus(e.ProviderStatus)
	e.Redactions += f.count
	return e, nil
}

func (f *keyFilter) providerStatus(src *datago.ProviderStatus) *datago.ProviderStatus {
	if src == nil {
		return nil
	}
	s := *src
	s.Source = f.text(s.Source)
	s.Code = f.text(s.Code)
	s.Message = f.text(s.Message)
	s.ReasonCode = f.text(s.ReasonCode)
	s.AuthMessage = f.text(s.AuthMessage)
	s.ErrorMessage = f.text(s.ErrorMessage)
	return &s
}

// Preserve the original markup and unrelated character references. Check the
// decoded result too, so a match split across tokens cannot escape inspection.
func (f *keyFilter) xmlBody(body string) (string, bool) {
	d := xml.NewDecoder(strings.NewReader(body))
	var out strings.Builder
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false
		}
		raw := body[start:d.InputOffset()]
		if text, ok := tok.(xml.CharData); ok {
			if value := f.text(string(text)); value != string(text) {
				if err := xml.EscapeText(&out, []byte(value)); err != nil {
					return "", false
				}
				continue
			}
		} else {
			raw = f.text(raw)
		}
		out.WriteString(raw)
	}
	body = out.String()
	d = xml.NewDecoder(strings.NewReader(body))
	var content strings.Builder
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false
		}
		switch v := tok.(type) {
		case xml.CharData:
			content.Write(v)
		case xml.StartElement:
			for _, a := range v.Attr {
				if f.contains(a.Value) {
					return "", false
				}
			}
		}
	}
	return body, !f.contains(content.String()) && !f.contains(body)
}

// Registry identities and endpoints must never be rewritten to masking tokens.
// Check decoded metadata before enrichment, diffing or persistence.
func fetchPublicCatalog(ctx context.Context, client datago.HTTPClient, opts datago.ImportOptions) ([]datago.OpenDataListRow, datago.ImportResult, error) {
	rows, result, err := datago.FetchDataGoKrOpenDataList(ctx, client, opts)
	f := newKeyFilter(opts.ServiceKey)
	if err != nil {
		return nil, result, errors.New(f.text(err.Error()))
	}
	for i := range rows {
		row := reflect.ValueOf(&rows[i]).Elem()
		for j := 0; j < row.NumField(); j++ {
			field := row.Field(j)
			if field.Kind() == reflect.Int {
				continue
			} // request count
			if field.Kind() != reflect.String || f.contains(field.String()) {
				return nil, result, errors.New("목록에서 인증키를 안전하게 제외할 수 없어 저장을 중단했습니다")
			}
		}
	}
	return rows, result, nil
}

func protectedParams(params map[string]string, key string) map[string]string {
	if len(params) == 0 {
		return params
	}
	f := newKeyFilter(key)
	out := make(map[string]string, len(params))
	for name, value := range params {
		if !f.contains(name) {
			out[name] = f.text(value)
		}
	}
	return out
}
