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
	if !strings.ContainsAny(s, `%\&`) {
		return s
	}
	buf := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		buf = append(buf, s[i])
		for {
			n := len(buf)
			buf = reduceKeyEscape(buf)
			if len(buf) == n {
				break
			}
		}
	}
	return string(buf)
}

func reduceKeyEscape(b []byte) []byte {
	n := len(b)
	if n >= 3 && b[n-3] == '%' {
		if v, err := strconv.ParseUint(string(b[n-2:]), 16, 8); err == nil {
			return append(b[:n-3], byte(v))
		}
	}
	if n >= 2 && b[n-2] == '\\' {
		if i := strings.IndexByte(`"\/bfnrt`, b[n-1]); i >= 0 {
			return append(b[:n-2], "\"\\/\b\f\n\r\t"[i])
		}
	}
	if n >= 6 && b[n-6] == '\\' && b[n-5] == 'u' {
		v, err := strconv.ParseUint(string(b[n-4:]), 16, 16)
		if err != nil {
			return b
		}
		r := rune(v)
		if !utf16.IsSurrogate(r) {
			return utf8.AppendRune(b[:n-6], r)
		}
		if n >= 12 && b[n-12] == '\\' && b[n-11] == 'u' {
			hi, err := strconv.ParseUint(string(b[n-10:n-6]), 16, 16)
			if pair := utf16.DecodeRune(rune(hi), r); err == nil && pair != utf8.RuneError {
				return utf8.AppendRune(b[:n-12], pair)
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
				return utf8.AppendRune(b[:i], r)
			}
		}
	}
	return b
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
	return f.key != "" && strings.Contains(normalizedKeyText(s), f.key)
}

func (f *keyFilter) text(s string) string {
	if f.key == "" {
		return s
	}
	normal := normalizedKeyText(s)
	n := strings.Count(normal, f.key)
	if n == 0 {
		return s
	}
	f.count += n
	// Without a one-to-one source span, omit the diagnostic rather than
	// outputting decoded text or a partial credential.
	if normal != s {
		return "REDACTED"
	}
	return strings.ReplaceAll(s, f.key, "REDACTED")
}

func redactCredentialText(s, key string) string { return newKeyFilter(key).text(s) }

func (f *keyFilter) exact(s string) bool {
	return f.key != "" && normalizedKeyText(s) == f.key
}

// Edit only string tokens, not the decoded document: preserve numbers, duplicate
// names, whitespace, and unrelated values containing a partial match.
func (f *keyFilter) jsonBody(s string, failure bool) string {
	var out strings.Builder
	last := 0
	field := ""
	var parents []string
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{', '[':
			parents = append(parents, field)
			field = ""
		case '}', ']':
			parents = parents[:len(parents)-1]
			field = ""
		}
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
		isName := strings.HasPrefix(strings.TrimLeft(s[i+1:], " \r\n\t"), ":")
		replacement := value
		if f.exact(value) {
			replacement = "REDACTED"
			f.count++
		} else if failure || (!isName && diagnosticField(parents, field)) {
			replacement = f.text(value)
		}
		if isName {
			field = value
		} else {
			field = ""
		}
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

func diagnosticField(parents []string, name string) bool {
	if len(parents) == 0 {
		return false
	}
	switch strings.ToLower(parents[len(parents)-1]) {
	case "header", "responseheader", "error", "cmmmsgheader":
		return true
	}
	if len(parents) > 1 {
		return false
	}
	switch strings.ToLower(name) {
	case "message", "msg", "resultmsg", "errmsg", "errormessage", "authmsg", "returnauthmsg", "url", "error":
		return true
	}
	return false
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
		e.Body = f.jsonBody(e.Body, !e.OK)
	case strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(e.Body, "\ufeff")), "<"):
		var safe bool
		e.Body, safe = f.xmlBody(e.Body)
		if !safe {
			return datago.ResponseEnvelope{}, unsafeBody
		}
	case !e.OK || f.exact(e.Body):
		e.Body = f.text(e.Body)
	case f.text(e.Body) != e.Body:
		return datago.ResponseEnvelope{}, unsafeBody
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

// Compare decoded XML text but replace only its original byte span. Refuse
// ambiguous matches (split tokens, attributes or markup) rather than re-encode XML.
func (f *keyFilter) xmlBody(body string) (string, bool) {
	d := xml.NewDecoder(strings.NewReader(body))
	var out, content strings.Builder
	last := 0
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false
		}
		switch v := tok.(type) {
		case xml.CharData:
			if f.exact(string(v)) {
				out.WriteString(body[last:start])
				out.WriteString("REDACTED")
				last = int(d.InputOffset())
				f.count++
				content.WriteString("REDACTED")
			} else {
				content.Write(v)
			}
		case xml.StartElement:
			for _, attr := range v.Attr {
				if f.text(attr.Value) != attr.Value {
					return "", false
				}
			}
		}
	}
	if last > 0 {
		out.WriteString(body[last:])
		body = out.String()
	}
	if f.contains(content.String()) || f.text(body) != body {
		return "", false
	}
	return body, true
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
