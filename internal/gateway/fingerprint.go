package gateway

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"strconv"
)

// fingerprint returns a short digest of the values v that is equal for equal
// values. Unlike a digest of their %#v form, it follows pointers, so that
// equal settings held behind different pointers, as after each reload, get
// the same fingerprint.
func fingerprint(v ...any) string {
	p := printer{seen: map[uintptr]bool{}}
	for _, x := range v {
		p.value(reflect.ValueOf(x))
		p.buf.WriteByte(';')
	}
	sum := sha256.Sum256(p.buf.Bytes())
	return hex.EncodeToString(sum[:8])
}

// printer writes a value in a form that tells unequal values apart.
type printer struct {
	buf  bytes.Buffer
	seen map[uintptr]bool // pointers being printed, against cycles
}

func (p *printer) value(v reflect.Value) {
	if !v.IsValid() {
		p.buf.WriteString("nil")
		return
	}
	switch v.Kind() {
	case reflect.Bool:
		p.buf.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		p.buf.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		p.buf.WriteString(strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		p.buf.WriteString(strconv.FormatFloat(v.Float(), 'g', -1, 64))
	case reflect.Complex64, reflect.Complex128:
		p.buf.WriteString(strconv.FormatComplex(v.Complex(), 'g', -1, 128))
	case reflect.String:
		p.buf.WriteString(strconv.Quote(v.String()))
	case reflect.Pointer:
		if v.IsNil() {
			p.buf.WriteString("nil")
			return
		}
		addr := v.Pointer()
		if p.seen[addr] {
			p.buf.WriteString("<cycle>")
			return
		}
		p.seen[addr] = true
		p.buf.WriteByte('&')
		p.value(v.Elem())
		delete(p.seen, addr)
	case reflect.Interface:
		if v.IsNil() {
			p.buf.WriteString("nil")
			return
		}
		p.buf.WriteString(v.Elem().Type().String())
		p.buf.WriteByte('(')
		p.value(v.Elem())
		p.buf.WriteByte(')')
	case reflect.Struct:
		t := v.Type()
		p.buf.WriteString(t.String())
		p.buf.WriteByte('{')
		for i := range v.NumField() {
			p.buf.WriteString(t.Field(i).Name)
			p.buf.WriteByte(':')
			p.value(v.Field(i))
			p.buf.WriteByte(',')
		}
		p.buf.WriteByte('}')
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			p.buf.WriteString("nil")
			return
		}
		p.buf.WriteByte('[')
		for i := range v.Len() {
			p.value(v.Index(i))
			p.buf.WriteByte(',')
		}
		p.buf.WriteByte(']')
	case reflect.Map:
		if v.IsNil() {
			p.buf.WriteString("nil")
			return
		}
		type entry struct{ key, value []byte }
		entries := make([]entry, 0, v.Len())
		for it := v.MapRange(); it.Next(); {
			k := printer{seen: p.seen}
			k.value(it.Key())
			e := printer{seen: p.seen}
			e.value(it.Value())
			entries = append(entries, entry{k.buf.Bytes(), e.buf.Bytes()})
		}
		slices.SortFunc(entries, func(a, b entry) int { return cmp.Or(bytes.Compare(a.key, b.key), bytes.Compare(a.value, b.value)) })
		p.buf.WriteByte('{')
		for _, e := range entries {
			p.buf.Write(e.key)
			p.buf.WriteByte(':')
			p.buf.Write(e.value)
			p.buf.WriteByte(',')
		}
		p.buf.WriteByte('}')
	default:
		// Functions, channels and unsafe pointers are equal only to
		// themselves.
		fmt.Fprintf(&p.buf, "%s(%#x)", v.Type(), v.Pointer())
	}
}
