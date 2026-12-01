package services

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func preflightTestZip(t *testing.T, count int, comment string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := range count {
		if _, err := w.Create(fmt.Sprintf("file-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func preflightTestSize65535(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: name, Comment: string(bytes.Repeat([]byte{'x'}, 65535-46-len(name)))}
	f, err := w.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("contents")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint32(buf.Bytes()[buf.Len()-10:]); got != 65535 {
		t.Fatalf("central directory size = %d, want 65535", got)
	}
	return buf.Bytes()
}

func preflightTestZIP64(data []byte, prefix []byte) []byte {
	end := len(data) - 22
	out := append(append([]byte(nil), prefix...), data[:end]...)
	p := len(out)
	end64 := make([]byte, 56)
	binary.LittleEndian.PutUint32(end64, 0x06064b50)
	binary.LittleEndian.PutUint64(end64[4:], 44)
	binary.LittleEndian.PutUint16(end64[12:], 45)
	binary.LittleEndian.PutUint16(end64[14:], 45)
	binary.LittleEndian.PutUint64(end64[24:], uint64(binary.LittleEndian.Uint16(data[end+8:])))
	binary.LittleEndian.PutUint64(end64[32:], uint64(binary.LittleEndian.Uint16(data[end+10:])))
	binary.LittleEndian.PutUint64(end64[40:], uint64(binary.LittleEndian.Uint32(data[end+12:])))
	binary.LittleEndian.PutUint64(end64[48:], uint64(binary.LittleEndian.Uint32(data[end+16:])))
	out = append(out, end64...)
	locator := make([]byte, 20)
	binary.LittleEndian.PutUint32(locator, 0x07064b50)
	binary.LittleEndian.PutUint64(locator[8:], uint64(p))
	binary.LittleEndian.PutUint32(locator[16:], 1)
	out = append(out, locator...)
	endRecord := append([]byte(nil), data[end:]...)
	binary.LittleEndian.PutUint16(endRecord[8:], 0xffff)
	binary.LittleEndian.PutUint16(endRecord[10:], 0xffff)
	binary.LittleEndian.PutUint32(endRecord[12:], 0xffffffff)
	binary.LittleEndian.PutUint32(endRecord[16:], 0xffffffff)
	return append(out, endRecord...)
}

func TestCatalogZipPreflightValid(t *testing.T) {
	ordinary := preflightTestZip(t, 2, "")
	size65535 := preflightTestSize65535(t, "file")
	zip64Size65535 := preflightTestZIP64(size65535, nil)
	end := len(zip64Size65535) - 22
	binary.LittleEndian.PutUint16(zip64Size65535[end+8:], 1)
	binary.LittleEndian.PutUint16(zip64Size65535[end+10:], 1)
	binary.LittleEndian.PutUint32(zip64Size65535[end+12:], 65535)
	binary.LittleEndian.PutUint32(zip64Size65535[end+16:], binary.LittleEndian.Uint32(size65535[len(size65535)-6:]))
	cases := map[string][]byte{
		"empty":            preflightTestZip(t, 0, ""),
		"ordinary":         ordinary,
		"comment":          preflightTestZip(t, 2, string(bytes.Repeat([]byte{'x'}, 65535))),
		"limit":            preflightTestZip(t, catalogFileLimit, ""),
		"sfx":              append([]byte("self-extracting prefix"), ordinary...),
		"zip64":            preflightTestZIP64(ordinary, nil),
		"zip64 sfx":        preflightTestZIP64(ordinary, []byte("self-extracting prefix")),
		"size 65535":       size65535,
		"zip64 size 65535": zip64Size65535,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if err := catalogZipPreflight(data); err != nil {
				t.Fatalf("preflight rejected valid archive: %v", err)
			}
			if _, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err != nil {
				t.Fatalf("archive/zip rejected archive: %v", err)
			}
			if _, err := catalogZip(data); err != nil {
				t.Fatalf("catalog rejected valid archive: %v", err)
			}
		})
	}
}

func TestCatalogZipPreflightRejects(t *testing.T) {
	ordinary := preflightTestZip(t, 2, "")
	size65535 := preflightTestSize65535(t, "file")
	mutate65535 := func(fn func([]byte)) []byte {
		b := append([]byte(nil), size65535...)
		fn(b)
		return b
	}
	zip64Size65535 := preflightTestZIP64(size65535, nil)
	end65535 := len(zip64Size65535) - 22
	binary.LittleEndian.PutUint16(zip64Size65535[end65535+8:], 1)
	binary.LittleEndian.PutUint16(zip64Size65535[end65535+10:], 1)
	binary.LittleEndian.PutUint32(zip64Size65535[end65535+12:], 65535)
	binary.LittleEndian.PutUint32(zip64Size65535[end65535+16:], binary.LittleEndian.Uint32(size65535[len(size65535)-6:]))
	forgedSizeZIP64 := append([]byte(nil), zip64Size65535...)
	binary.LittleEndian.PutUint64(forgedSizeZIP64[end65535-20-56+24:], 65536)
	binary.LittleEndian.PutUint64(forgedSizeZIP64[end65535-20-56+32:], 65536)
	mutate := func(fn func([]byte)) []byte {
		b := append([]byte(nil), ordinary...)
		fn(b)
		return b
	}
	dir := int(binary.LittleEndian.Uint32(ordinary[len(ordinary)-6:]))
	zip64 := preflightTestZIP64(ordinary, nil)
	forgedZIP64 := append([]byte(nil), zip64...)
	zip64End := len(forgedZIP64) - 22 - 20 - 56
	binary.LittleEndian.PutUint64(forgedZIP64[zip64End+24:], 65536)
	binary.LittleEndian.PutUint64(forgedZIP64[zip64End+32:], 65536)
	wrapped := preflightTestZIP64(ordinary, nil)
	end64 := len(wrapped) - 22 - 20 - 56
	var hidden bytes.Buffer
	for range 65536 {
		header := make([]byte, 46)
		binary.LittleEndian.PutUint32(header, 0x02014b50)
		hidden.Write(header)
	}
	wrapped = append(append(append([]byte(nil), wrapped[:end64]...), hidden.Bytes()...), wrapped[end64:]...)
	end64 += hidden.Len()
	dirSize := binary.LittleEndian.Uint64(wrapped[end64+40:]) + uint64(hidden.Len())
	binary.LittleEndian.PutUint64(wrapped[end64+40:], dirSize)
	binary.LittleEndian.PutUint64(wrapped[end64+48:], uint64(dir))
	binary.LittleEndian.PutUint64(wrapped[end64+56+8:], uint64(end64))

	// A low 16-bit count can conceal an entire additional 65536 records.
	const records = 65537
	forged := make([]byte, records*46+22)
	for i := range records {
		binary.LittleEndian.PutUint32(forged[i*46:], 0x02014b50)
	}
	end := records * 46
	binary.LittleEndian.PutUint32(forged[end:], 0x06054b50)
	binary.LittleEndian.PutUint16(forged[end+8:], 1)
	binary.LittleEndian.PutUint16(forged[end+10:], 1)
	binary.LittleEndian.PutUint32(forged[end+12:], uint32(end))

	cases := map[string][]byte{
		"too many":                      preflightTestZip(t, catalogFileLimit+1, ""),
		"forged count wrap":             forged,
		"zip64 hidden entries":          wrapped,
		"zip64 huge count":              forgedZIP64,
		"size 65535 forged zip64 count": forgedSizeZIP64,
		"size 65535 wrong count": mutate65535(func(b []byte) {
			binary.LittleEndian.PutUint16(b[len(b)-14:], 2)
			binary.LittleEndian.PutUint16(b[len(b)-12:], 2)
		}),
		"size 65535 bad header length": mutate65535(func(b []byte) {
			dir := int(binary.LittleEndian.Uint32(b[len(b)-6:]))
			binary.LittleEndian.PutUint16(b[dir+32:], 0xffff)
		}),
		"size 65535 invalid zip64 locator": func() []byte {
			b := append([]byte(nil), zip64Size65535...)
			binary.LittleEndian.PutUint32(b[len(b)-22-20+16:], 2)
			return b
		}(),
		"size 65535 missing required zip64": mutate65535(func(b []byte) {
			binary.LittleEndian.PutUint32(b[len(b)-6:], 0xffffffff)
		}),
		"wrong count": mutate(func(b []byte) {
			binary.LittleEndian.PutUint16(b[len(b)-12:], 1)
			binary.LittleEndian.PutUint16(b[len(b)-14:], 1)
		}),
		"bad filename length":      mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[dir+28:], 0xffff) }),
		"bad extra length":         mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[dir+30:], 0xffff) }),
		"bad entry comment length": mutate(func(b []byte) { binary.LittleEndian.PutUint16(b[dir+32:], 0xffff) }),
		"bad directory offset":     mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[len(b)-6:], 0xfffffffe) }),
		"bad directory size":       mutate(func(b []byte) { binary.LittleEndian.PutUint32(b[len(b)-10:], 0xfffffffe) }),
		"truncated comment":        append(append([]byte(nil), ordinary[:len(ordinary)-2]...), 1, 0),
		"trailing bytes":           append(append([]byte(nil), ordinary...), 0),
		"truncated":                ordinary[:len(ordinary)-1],
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if err := catalogZipPreflight(data); err == nil {
				t.Fatal("preflight accepted invalid or oversized archive")
			}
			if _, err := catalogZip(data); err == nil {
				t.Fatal("catalog accepted invalid or oversized archive")
			}
		})
	}
}

func TestCatalogZipSize65535RejectsUnsafePath(t *testing.T) {
	if _, err := catalogZip(preflightTestSize65535(t, "../file")); err == nil {
		t.Fatal("catalog accepted unsafe archive path")
	}
}
