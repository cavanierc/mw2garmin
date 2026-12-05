package fit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"testing"
	"time"
)

type testField struct {
	num, size, base byte
}

// builder assembles a small FIT file message by message.
type builder struct {
	body  bytes.Buffer
	spans map[string][2]int // payload ranges, relative to the body
}

func (b *builder) define(local byte, global uint16, bigEndian bool, fields []testField, devFields ...testField) {
	header := 0x40 | local
	if len(devFields) > 0 {
		header |= 0x20
	}
	b.body.WriteByte(header)
	b.body.WriteByte(0)
	if bigEndian {
		b.body.WriteByte(1)
		binary.Write(&b.body, binary.BigEndian, global)
	} else {
		b.body.WriteByte(0)
		binary.Write(&b.body, binary.LittleEndian, global)
	}
	b.body.WriteByte(byte(len(fields)))
	for _, f := range fields {
		b.body.Write([]byte{f.num, f.size, f.base})
	}
	if len(devFields) > 0 {
		b.body.WriteByte(byte(len(devFields)))
		for _, f := range devFields {
			b.body.Write([]byte{f.num, f.size, f.base})
		}
	}
}

func (b *builder) data(name string, header byte, payload ...[]byte) {
	b.body.WriteByte(header)
	start := b.body.Len()
	for _, p := range payload {
		b.body.Write(p)
	}
	if name != "" {
		if b.spans == nil {
			b.spans = map[string][2]int{}
		}
		b.spans[name] = [2]int{start + 14, b.body.Len() + 14}
	}
}

func (b *builder) file() []byte {
	out := make([]byte, 14, 14+b.body.Len()+2)
	out[0], out[1] = 14, 0x20
	binary.LittleEndian.PutUint16(out[2:], 2195)
	binary.LittleEndian.PutUint32(out[4:], uint32(b.body.Len()))
	copy(out[8:], ".FIT")
	binary.LittleEndian.PutUint16(out[12:], crc16(out[:12]))
	out = append(out, b.body.Bytes()...)
	return binary.LittleEndian.AppendUint16(out, crc16(out))
}

func le16(v uint16) []byte { return binary.LittleEndian.AppendUint16(nil, v) }
func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
func be16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
func str(s string, size int) []byte {
	out := make([]byte, size)
	copy(out, s)
	return out
}

// FIT timestamp of 2026-12-05T10:04:22Z
var testStart = uint32(time.Date(2026, 12, 5, 10, 4, 22, 0, time.UTC).Unix() - epoch)

func sample() (*builder, []byte) {
	b := &builder{}
	// file_id: type, manufacturer, product, serial, time_created, product_name
	b.define(0, mesgFileID, false, []testField{{0, 1, 0x00}, {1, 2, 0x84}, {2, 2, 0x84}, {3, 4, 0x8C}, {4, 4, 0x86}, {8, 12, 0x07}})
	b.data("file_id", 0, []byte{4}, le16(331), le16(3570), le32(424242), le32(testStart), str("MyWhoosh", 12))
	// creator device_info, big-endian: device_index, manufacturer, product, software, hardware, name
	b.define(1, mesgDeviceInfo, true, []testField{{0, 1, 0x02}, {2, 2, 0x84}, {4, 2, 0x84}, {5, 2, 0x84}, {6, 1, 0x02}, {27, 20, 0x07}})
	b.data("creator", 1, []byte{0}, be16(331), be16(3570), be16(4302), []byte{7}, str("MyWhoosh", 20))
	b.data("sensor", 1, []byte{1}, be16(89), be16(11), be16(100), []byte{3}, str("Trainer", 20))
	// records with a developer field, then one with a compressed timestamp header
	b.define(2, mesgRecord, false, []testField{{253, 4, 0x86}, {7, 2, 0x84}}, testField{0, 2, 0})
	b.data("", 2, le32(testStart), le16(180), le16(9))
	b.data("", 2, le32(testStart+1), le16(185), le16(9))
	b.define(3, mesgRecord, false, []testField{{7, 2, 0x84}})
	b.data("", 0x80|3<<5|2, le16(190))
	// session: start_time, sport, sub_sport, total_elapsed_time, total_timer_time
	b.define(0, mesgSession, false, []testField{{2, 4, 0x86}, {5, 1, 0x00}, {6, 1, 0x00}, {7, 4, 0x86}, {8, 4, 0x86}})
	b.data("", 0, le32(testStart), []byte{2, 58}, le32(1745000), le32(1740000))
	return b, b.file()
}

func u16(v uint16) *uint16 { return &v }

func TestInspect(t *testing.T) {
	_, data := sample()
	info, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if info.FileType != FileTypeActivity || info.FileIDs != 1 || info.Records != 3 || info.Sessions != 1 {
		t.Fatalf("structure: %+v", info)
	}
	if info.FileID.Manufacturer != 331 || info.FileID.Product != 3570 || info.FileID.ProductName != "MyWhoosh" {
		t.Fatalf("file_id: %+v", info.FileID)
	}
	c := info.Creator
	if c == nil || c.Manufacturer != 331 || c.Product != 3570 || *c.SoftwareVersion != 4302 || *c.HardwareVersion != 7 {
		t.Fatalf("creator: %+v", c)
	}
	want := time.Date(2026, 12, 5, 10, 4, 22, 0, time.UTC)
	if !info.Start.Equal(want) || info.Elapsed != 1745*time.Second || info.Sport != 2 || info.SubSport != 58 {
		t.Fatalf("session: %v %v sport %d/%d", info.Start, info.Elapsed, info.Sport, info.SubSport)
	}
}

func TestPatchTouchesOnlyIdentity(t *testing.T) {
	b, data := sample()
	id := Identity{Manufacturer: 1, Product: 4315, ProductName: "Forerunner 965", SoftwareVersion: u16(2114)}
	out, changes, err := Patch(data, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(data) || len(changes) == 0 {
		t.Fatalf("len %d vs %d, %d changes", len(out), len(data), len(changes))
	}
	allowed := func(i int) bool {
		for _, name := range []string{"file_id", "creator"} {
			if s := b.spans[name]; i >= s[0] && i < s[1] {
				return true
			}
		}
		return i >= len(data)-2
	}
	for i := range data {
		if data[i] != out[i] && !allowed(i) {
			t.Fatalf("byte %d changed outside the identity fields", i)
		}
	}
	// serial number and creation time of file_id must survive
	s := b.spans["file_id"]
	if !bytes.Equal(out[s[0]+5:s[0]+13], data[s[0]+5:s[0]+13]) {
		t.Fatal("file_id serial or time_created changed")
	}
	info, err := Inspect(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.FileID.Manufacturer != 1 || info.FileID.Product != 4315 {
		t.Fatalf("file_id: %+v", info.FileID)
	}
	// the name does not fit in the 12-byte file_id field, so it is dropped there
	if info.FileID.ProductName != "" {
		t.Fatalf("file_id name: %q", info.FileID.ProductName)
	}
	c := info.Creator
	if c.Manufacturer != 1 || c.Product != 4315 || *c.SoftwareVersion != 2114 || c.HardwareVersion != nil || c.ProductName != "Forerunner 965" {
		t.Fatalf("creator: %+v", c)
	}
	if info.Records != 3 || info.Elapsed != 1745*time.Second {
		t.Fatalf("ride data changed: %+v", info)
	}
	// patching again is a no-op
	again, changes, err := Patch(out, id)
	if err != nil || len(changes) != 0 || !bytes.Equal(again, out) {
		t.Fatalf("second patch: %v, %d changes", err, len(changes))
	}
}

func TestRejectsDamagedFiles(t *testing.T) {
	_, data := sample()
	flipped := bytes.Clone(data)
	flipped[40] ^= 0xFF
	truncated := data[:len(data)-5]
	chained := append(bytes.Clone(data), data...)
	for name, bad := range map[string][]byte{"flipped": flipped, "truncated": truncated, "chained": chained, "empty": nil} {
		if err := Check(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
		if _, _, err := Patch(bad, Identity{Manufacturer: 1, Product: 4315}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s patch: got %v", name, err)
		}
	}
}

func TestPatchRefusesNonActivity(t *testing.T) {
	b := &builder{}
	b.define(0, mesgFileID, false, []testField{{0, 1, 0x00}, {1, 2, 0x84}, {2, 2, 0x84}})
	b.data("", 0, []byte{6}, le16(331), le16(1)) // 6 = course
	if _, _, err := Patch(b.file(), Identity{Manufacturer: 1, Product: 4315}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

// Set MW2GARMIN_TEST_FIT to a real activity file to check it round-trips.
func TestRealFile(t *testing.T) {
	path := os.Getenv("MW2GARMIN_TEST_FIT")
	if path == "" {
		t.Skip("MW2GARMIN_TEST_FIT not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("file_id %+v, creator %+v, start %v, elapsed %v, %d records", info.FileID, info.Creator, info.Start, info.Elapsed, info.Records)
	if info.Creator == nil {
		t.Fatal("no creator device_info")
	}
	out, changes, err := Patch(data, *info.Creator)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("changes when re-applying its own identity: %v", changes)
	if len(out) != len(data) {
		t.Fatal("size changed")
	}
}
