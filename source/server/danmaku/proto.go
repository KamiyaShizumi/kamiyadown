package danmaku

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
)

var errProtoEOF = errors.New("unexpected EOF in protobuf stream")

func maybeGunzip(raw []byte) []byte {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err == nil {
			defer gr.Close()
			var buf bytes.Buffer
			est := len(raw) * 4
			if est < 4096 {
				est = 4096
			}
			buf.Grow(est)
			if _, rerr := io.Copy(&buf, gr); rerr == nil {
				return buf.Bytes()
			}
		}
	}
	return raw
}

func readVarint(data []byte, pos int) (uint64, int, error) {
	var res uint64
	var shift uint
	for pos < len(data) {
		b := data[pos]
		pos++
		res |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return res, pos, nil
		}
		shift += 7
		if shift >= 64 {
			return 0, pos, errors.New("varint overflow")
		}
	}
	return 0, pos, errProtoEOF
}

func skipField(data []byte, pos int, wireType uint64) (int, error) {
	switch wireType {
	case 0:
		_, next, err := readVarint(data, pos)
		return next, err
	case 1:
		if pos+8 > len(data) {
			return pos, errProtoEOF
		}
		return pos + 8, nil
	case 2:
		ln, next, err := readVarint(data, pos)
		if err != nil {
			return next, err
		}
		end := next + int(ln)
		if int(ln) < 0 || end > len(data) {
			return len(data), errProtoEOF
		}
		return end, nil
	case 5:
		if pos+4 > len(data) {
			return pos, errProtoEOF
		}
		return pos + 4, nil
	default:
		return len(data), errors.New("unsupported protobuf wire type")
	}
}

// DecodeWebViewReply decodes bilibili.community.service.dm.v1.DmWebViewReply.
func DecodeWebViewReply(raw []byte) (ViewMeta, error) {
	data := maybeGunzip(raw)
	meta := ViewMeta{PageSizeMs: 360000}
	pos := 0
	for pos < len(data) {
		tag, next, err := readVarint(data, pos)
		if err != nil {
			return meta, err
		}
		pos = next
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			v, n, err := readVarint(data, pos)
			if err != nil {
				return meta, err
			}
			meta.State = int32(v)
			pos = n
		case fn == 4 && wt == 2:
			ln, n, err := readVarint(data, pos)
			if err != nil {
				return meta, err
			}
			end := n + int(ln)
			if int(ln) < 0 || end > len(data) {
				return meta, errProtoEOF
			}
			ps, tot, err := decodeDmSegConfig(data[n:end])
			if err != nil {
				return meta, err
			}
			if ps > 0 {
				meta.PageSizeMs = ps
			}
			if tot > 0 {
				meta.TotalSegs = tot
			}
			pos = end
		case fn == 6 && wt == 2:
			ln, n, err := readVarint(data, pos)
			if err != nil {
				return meta, err
			}
			end := n + int(ln)
			if int(ln) < 0 || end > len(data) {
				return meta, errProtoEOF
			}
			if s := string(data[n:end]); s != "" {
				meta.SpecialDMs = append(meta.SpecialDMs, s)
			}
			pos = end
		case fn == 8 && wt == 0:
			v, n, err := readVarint(data, pos)
			if err != nil {
				return meta, err
			}
			meta.Count = int64(v)
			pos = n
		default:
			n, err := skipField(data, pos, wt)
			if err != nil {
				return meta, err
			}
			pos = n
		}
	}
	return meta, nil
}

func decodeDmSegConfig(data []byte) (pageSize int64, total int64, err error) {
	pos := 0
	for pos < len(data) {
		tag, next, err := readVarint(data, pos)
		if err != nil {
			return pageSize, total, err
		}
		pos = next
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 0:
			v, n, err := readVarint(data, pos)
			if err != nil {
				return pageSize, total, err
			}
			pageSize = int64(v)
			pos = n
		case fn == 2 && wt == 0:
			v, n, err := readVarint(data, pos)
			if err != nil {
				return pageSize, total, err
			}
			total = int64(v)
			pos = n
		default:
			n, err := skipField(data, pos, wt)
			if err != nil {
				return pageSize, total, err
			}
			pos = n
		}
	}
	return pageSize, total, nil
}

// DecodeSegReply decodes DmSegMobileReply (shared by seg.so and specialDms .bin files).
func DecodeSegReply(raw []byte) ([]Elem, int32, error) {
	data := maybeGunzip(raw)
	est := len(data) / 56
	if est < 16 {
		est = 16
	}
	elems := make([]Elem, 0, est)
	var state int32
	pos := 0
	for pos < len(data) {
		tag, next, err := readVarint(data, pos)
		if err != nil {
			return elems, state, err
		}
		pos = next
		fn, wt := tag>>3, tag&7
		switch {
		case fn == 1 && wt == 2:
			ln, n, err := readVarint(data, pos)
			if err != nil {
				return elems, state, err
			}
			end := n + int(ln)
			if int(ln) < 0 || end > len(data) {
				return elems, state, errProtoEOF
			}
			elem, err := decodeElem(data[n:end])
			if err != nil {
				return elems, state, err
			}
			elems = append(elems, elem)
			pos = end
		case fn == 2 && wt == 0:
			v, n, err := readVarint(data, pos)
			if err != nil {
				return elems, state, err
			}
			state = int32(v)
			pos = n
		default:
			n, err := skipField(data, pos, wt)
			if err != nil {
				return elems, state, err
			}
			pos = n
		}
	}
	return elems, state, nil
}

func decodeElem(data []byte) (Elem, error) {
	var e Elem
	pos := 0
	for pos < len(data) {
		tag, next, err := readVarint(data, pos)
		if err != nil {
			return e, err
		}
		pos = next
		fn, wt := tag>>3, tag&7
		if wt == 0 {
			v, n, err := readVarint(data, pos)
			if err != nil {
				return e, err
			}
			pos = n
			switch fn {
			case 1:
				e.ID = int64(v)
			case 2:
				e.Progress = int32(v)
			case 3:
				e.Mode = int32(v)
			case 4:
				e.FontSize = int32(v)
			case 5:
				e.Color = uint32(v)
			case 8:
				e.CTime = int64(v)
			case 9:
				e.Weight = int32(v)
			case 11:
				e.Pool = int32(v)
			}
		} else if wt == 2 {
			ln, n, err := readVarint(data, pos)
			if err != nil {
				return e, err
			}
			end := n + int(ln)
			if int(ln) < 0 || end > len(data) {
				return e, errProtoEOF
			}
			val := string(data[n:end])
			pos = end
			switch fn {
			case 6:
				e.MidHash = val
			case 7:
				e.Content = val
			case 10:
				e.Action = val
			case 12:
				e.IDStr = val
			}
		} else {
			n, err := skipField(data, pos, wt)
			if err != nil {
				return e, err
			}
			pos = n
		}
	}
	return e, nil
}
