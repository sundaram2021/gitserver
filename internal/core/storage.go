package core

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"sync"

	"gitserver/internal/utils"
)

// Object IDs always cover the original bytes, independent of encoding.
// Test for a legacy raw object by its ID first: any byte prefix, including
// the compression marker, can legitimately occur in an old binary file.
const compressedHeader = "\x00GitServer:zlib:1\x00"
const maxCompressedObject = 32 << 20

var compressors = sync.Pool{New: func() any {
	w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
	return w
}}

func encodeObject(data []byte) []byte {
	if len(data) < 512 || len(data) > maxCompressedObject {
		return data
	}
	var out bytes.Buffer
	out.WriteString(compressedHeader)
	w := compressors.Get().(*zlib.Writer)
	w.Reset(&out)
	w.Write(data)
	w.Close()
	w.Reset(io.Discard)
	compressors.Put(w)
	if out.Len() >= len(data) {
		return data
	}
	return out.Bytes()
}

func decodeObject(id string, data []byte) ([]byte, error) {
	if utils.GenerateHash(string(data)) == id {
		return data, nil
	}
	if bytes.HasPrefix(data, []byte(compressedHeader)) {
		src := bytes.NewReader(data[len(compressedHeader):])
		z, err := zlib.NewReader(src)
		if err == nil {
			raw, err := io.ReadAll(io.LimitReader(z, maxCompressedObject+1))
			z.Close()
			if err == nil && src.Len() == 0 && len(raw) <= maxCompressedObject && utils.GenerateHash(string(raw)) == id {
				return raw, nil
			}
		}
	}
	return nil, fmt.Errorf("corrupt object %s", id)
}
