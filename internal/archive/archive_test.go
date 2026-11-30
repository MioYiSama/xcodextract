package archive

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"time"
)

func odcLinked(name string, ino, nlink int, mode uint32, mtime int64, data string) string {
	return fmt.Sprintf("070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00%s",
		1, ino, mode, 0, 0, nlink, 0, mtime, len(name)+1, len(data), name, data)
}

func odc(name string, mode uint32, mtime int64, data string) string {
	return odcLinked(name, 0, 1, mode, mtime, data)
}

func TestCPIO(t *testing.T) {
	stream := odc(".", 0o40755, 0, "") +
		odc("./dir", 0o40755, 100, "") +
		odcLinked("./dir/hello", 7, 2, 0o100444, 200, "hello world") +
		odc("./dir/link", 0o120755, 300, "hello") +
		odcLinked("./other/hello", 7, 2, 0o100444, 200, "NULLcanary\x00") +
		odcLinked("./dir/solo", 8, 1, 0o100644, 400, "") +
		odc("TRAILER!!!", 0, 0, "")
	r := NewCPIOReader(bytes.NewBufferString(stream))

	want := []Entry{
		{Path: "", Type: TypeDir, Mode: 0o755, ModTime: time.Unix(0, 0), Links: 1},
		{Path: "dir", Type: TypeDir, Mode: 0o755, ModTime: time.Unix(100, 0), Links: 1},
		{Path: "dir/hello", Type: TypeFile, Mode: 0o444, ModTime: time.Unix(200, 0), Size: 11, Links: 2},
		{Path: "dir/link", Type: TypeSymlink, Mode: 0o755, ModTime: time.Unix(300, 0), Linkname: "hello", Links: 1},
		{Path: "other/hello", Type: TypeHardlink, Mode: 0o444, ModTime: time.Unix(200, 0), Linkname: "dir/hello", Links: 2},
		{Path: "dir/solo", Type: TypeFile, Mode: 0o644, ModTime: time.Unix(400, 0), Links: 1},
	}
	for _, w := range want {
		e, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if *e != w {
			t.Fatalf("entry = %+v, want %+v", *e, w)
		}
		wantData := ""
		if e.Path == "dir/hello" {
			wantData = "hello world"
		}
		if data, err := io.ReadAll(r); err != nil || string(data) != wantData {
			t.Fatalf("%s: content = %q, %v; want %q", e.Path, data, err, wantData)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("err = %v, want io.EOF", err)
	}
}

type aaField struct {
	key string
	val []byte
}

func aaEntry(fields []aaField, blobs ...string) []byte {
	var h []byte
	for _, f := range fields {
		h = append(h, f.key...)
		h = append(h, f.val...)
	}
	out := []byte("AA01")
	out = binary.LittleEndian.AppendUint16(out, uint16(6+len(h)))
	out = append(out, h...)
	for _, b := range blobs {
		out = append(out, b...)
	}
	return out
}

func u16(v int) []byte { return binary.LittleEndian.AppendUint16(nil, uint16(v)) }

func pat(p string) aaField { return aaField{"PATP", append(u16(len(p)), p...)} }

func TestAA(t *testing.T) {
	mtm := binary.LittleEndian.AppendUint64(nil, 1794292966)
	mtm = binary.LittleEndian.AppendUint32(mtm, 500)
	var stream []byte
	stream = append(stream, aaEntry([]aaField{
		{"TYP1", []byte{'F'}},
		pat("dir/hello"),
		{"MOD2", u16(0o100644)},
		{"MTMT", mtm},
		{"XATA", u16(5)},
		{"DATB", binary.LittleEndian.AppendUint32(nil, 3)},
	}, "XXXXX", "abc")...)
	stream = append(stream, aaEntry([]aaField{
		{"TYP1", []byte{'F'}},
		pat("dir/unread"),
		{"DATA", u16(4)},
		{"XATA", u16(2)},
	}, "data", "xa")...)
	stream = append(stream, aaEntry([]aaField{
		{"TYP1", []byte{'L'}},
		pat("dir/link"),
		{"LNKP", append(u16(5), "hello"...)},
		{"FLG1", []byte{0x20}},
	})...)

	r := NewAAReader(bytes.NewReader(stream))
	e, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if e.Path != "dir/hello" || e.Type != TypeFile || e.Mode != fs.FileMode(0o644) || e.Size != 3 ||
		!e.ModTime.Equal(time.Unix(1794292966, 500)) {
		t.Fatalf("entry = %+v", *e)
	}
	data, err := io.ReadAll(r)
	if err != nil || string(data) != "abc" {
		t.Fatalf("content = %q, %v", data, err)
	}

	e, err = r.Next()
	if err != nil || e.Path != "dir/unread" || e.Size != 4 {
		t.Fatalf("entry = %+v, %v", e, err)
	}
	e, err = r.Next()
	if err != nil || e.Path != "dir/link" || e.Type != TypeSymlink || e.Linkname != "hello" {
		t.Fatalf("entry = %+v, %v", e, err)
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("err = %v, want io.EOF", err)
	}
}
