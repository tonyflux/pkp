package services

import (
	"encoding/binary"
	"errors"
)

// catalogZipPreflight bounds the central-directory records that archive/zip
// will read, rather than trusting the count in the end record.
func catalogZipPreflight(data []byte) error {
	invalid := errors.New("invalid zip central directory")
	tooMany := errors.New("archive contains too many files")
	if len(data) < 22 {
		return invalid
	}
	u16 := func(p int) uint16 { return binary.LittleEndian.Uint16(data[p:]) }
	u32 := func(p int) uint32 { return binary.LittleEndian.Uint32(data[p:]) }
	u64 := func(p int) uint64 { return binary.LittleEndian.Uint64(data[p:]) }

	// Match archive/zip's last-signature search, but require the comment to
	// end at EOF so a trailing or embedded end record is not ambiguous.
	end := -1
	start := len(data) - (22 + 65535)
	if start < 0 {
		start = 0
	}
	for p := len(data) - 22; p >= start; p-- {
		if u32(p) == 0x06054b50 {
			if p+22+int(u16(p+20)) != len(data) {
				return invalid
			}
			end = p
			break
		}
	}
	if end < 0 || u16(end+4) != 0 || u16(end+6) != 0 {
		return invalid
	}
	count := uint64(u16(end + 10))
	if u16(end+8) != uint16(count) {
		return invalid
	}
	size := uint64(u32(end + 12))
	offset := uint64(u32(end + 16))
	dirEnd := end

	// archive/zip uses the locator's offset as an absolute file offset.
	if count == 0xffff || size == 0xffff || size == 0xffffffff || offset == 0xffffffff {
		// Go does not use the ZIP64 locator for a 32-bit size sentinel alone.
		if size == 0xffffffff && count != 0xffff && offset != 0xffffffff {
			return invalid
		}
		loc := end - 20
		if loc < 0 || u32(loc) != 0x07064b50 {
			if count == 0xffff || size == 0xffffffff || offset == 0xffffffff {
				return invalid
			}
		} else {
			if u32(loc+4) != 0 || u32(loc+16) != 1 {
				return invalid
			}
			p64 := u64(loc + 8)
			if p64 > uint64(loc) || uint64(loc)-p64 < 56 {
				return invalid
			}
			p := int(p64)
			if u32(p) != 0x06064b50 || u64(p+4) < 44 || u64(p+4) != uint64(loc-p-12) || u32(p+16) != 0 || u32(p+20) != 0 {
				return invalid
			}
			count = u64(p + 32)
			if u64(p+24) != count {
				return invalid
			}
			size = u64(p + 40)
			offset = u64(p + 48)
			dirEnd = p
		}
	}
	if count > catalogFileLimit {
		return tooMany
	}
	if size > uint64(dirEnd) {
		return invalid
	}
	dirStart := dirEnd - int(size)
	if offset > uint64(dirStart) {
		return invalid
	}
	// archive/zip reads headers past the declared directory size.
	if dirEnd+4 <= len(data) && u32(dirEnd) == 0x02014b50 {
		return invalid
	}
	// Go may choose an absolute offset instead of the computed start.
	if offset < uint64(dirStart) && offset+4 <= uint64(len(data)) && u32(int(offset)) == 0x02014b50 {
		return invalid
	}

	p := dirStart
	var records uint64
	for p < dirEnd {
		if dirEnd-p < 46 || u32(p) != 0x02014b50 {
			return invalid
		}
		records++
		if records > catalogFileLimit {
			return tooMany
		}
		length := 46 + int(u16(p+28)) + int(u16(p+30)) + int(u16(p+32))
		if length > dirEnd-p {
			return invalid
		}
		p += length
	}
	if records != count {
		return invalid
	}
	return nil
}
