package services

import (
	"encoding/binary"
	"strings"
)

// Read only MS-SHLLINK's Unicode COMMAND_LINE_ARGUMENTS. Never ask the shell
// to load, resolve or execute an incoming link (its target may be remote).
func shellLinkKey(b []byte) string {
	const header = "\x4c\x00\x00\x00\x01\x14\x02\x00\x00\x00\x00\x00\xc0\x00\x00\x00\x00\x00\x00\x46"
	if len(b) < 76 || string(b[:20]) != header {
		return ""
	}
	le := binary.LittleEndian
	flags := b[20]
	if flags&0xa0 != 0xa0 { // HasArguments | IsUnicode
		return ""
	}
	b = b[76:]
	if flags&1 != 0 { // LinkTargetIDList
		if len(b) < 2 || int(le.Uint16(b)) > len(b)-2 {
			return ""
		}
		b = b[2+int(le.Uint16(b)):]
	}
	if flags&2 != 0 { // LinkInfo includes its own size
		if len(b) < 4 || le.Uint32(b) < 0x1c || le.Uint32(b) > uint32(len(b)) {
			return ""
		}
		b = b[le.Uint32(b):]
	}
	for field := byte(4); field < 32; field <<= 1 { // name, relative path, working dir
		if flags&field == 0 {
			continue
		}
		if len(b) < 2 || int(le.Uint16(b))*2 > len(b)-2 {
			return ""
		}
		b = b[2+int(le.Uint16(b))*2:]
	}
	var arg [len(shortcutArg) + 32]byte
	if len(b) < 2+len(arg)*2 {
		return ""
	}
	// Some shell writers count one terminating UTF-16 NUL (Wine).
	if n := int(le.Uint16(b)); n != len(arg) {
		if n != len(arg)+1 || len(b) < 2+2*n || le.Uint16(b[2*n:]) != 0 {
			return ""
		}
	}
	for i := range arg {
		if b[3+2*i] != 0 {
			return ""
		}
		arg[i] = b[2+2*i]
	}
	return strings.TrimPrefix(string(arg[:]), shortcutArg)
}
