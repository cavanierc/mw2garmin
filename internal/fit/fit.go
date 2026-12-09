// Package fit reads FIT activity files and rewrites the recording-device
// identity in place, without re-encoding the ride data.
package fit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"

	"mw2garmin/internal/i18n"
)

const (
	mesgFileID     = 0
	mesgSession    = 18
	mesgRecord     = 20
	mesgDeviceInfo = 23

	// FileTypeActivity is the file_id.type of an activity file.
	FileTypeActivity = 4
	// ManufacturerGarmin is Garmin's manufacturer number.
	ManufacturerGarmin = 1

	epoch = 631065600 // 1989-12-31T00:00:00Z as Unix time

	typeUint8  = 0x02
	typeString = 0x07
	typeUint16 = 0x84
)

// ErrInvalid marks data that is not a single, intact FIT file.
var ErrInvalid = i18n.Error("fichier FIT invalide")

func invalid(format string, args ...any) error {
	return i18n.Errorf("%w : %s", ErrInvalid, i18n.F(format, args...))
}

type fieldDef struct {
	num, size, base byte
	off             int
}

// valid reports whether v is not the "no value" marker of the field's type.
func (f fieldDef) valid(v uint64) bool {
	switch f.base & 0x1F {
	case 10, 11, 12: // uint8z, uint16z, uint32z
		return v != 0
	}
	return v != 1<<(8*uint(f.size))-1
}

type definition struct {
	global uint16
	order  binary.ByteOrder
	fields []fieldDef
	size   int
}

type message struct {
	def    *definition
	offset int // payload offset in the file
	data   []byte
}

func (m message) find(num byte) (fieldDef, bool) {
	for _, f := range m.def.fields {
		if f.num == num {
			return f, true
		}
	}
	return fieldDef{}, false
}

// value returns an integer field when it is present and set.
func (m message) value(num byte) (uint64, bool) {
	f, ok := m.find(num)
	if !ok {
		return 0, false
	}
	b := m.data[f.off : f.off+int(f.size)]
	var v uint64
	switch f.size {
	case 1:
		v = uint64(b[0])
	case 2:
		v = uint64(m.def.order.Uint16(b))
	case 4:
		v = uint64(m.def.order.Uint32(b))
	default:
		return 0, false
	}
	return v, f.valid(v)
}

func (m message) text(num byte) string {
	f, ok := m.find(num)
	if !ok || f.base != typeString {
		return ""
	}
	b := m.data[f.off : f.off+int(f.size)]
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// bounds validates the header and CRC and returns where the records start and end.
func bounds(data []byte) (start, end int, err error) {
	if len(data) < 14 {
		return 0, 0, invalid("trop court (%d octets)", len(data))
	}
	start = int(data[0])
	if start != 12 && start != 14 {
		return 0, 0, invalid("taille d'en-tête %d", start)
	}
	if string(data[8:12]) != ".FIT" {
		return 0, 0, invalid("signature .FIT absente")
	}
	end = start + int(binary.LittleEndian.Uint32(data[4:8]))
	if end+2 > len(data) {
		return 0, 0, invalid("fichier tronqué")
	}
	if end+2 < len(data) {
		return 0, 0, invalid("données après la fin du fichier (fichiers FIT chaînés non pris en charge)")
	}
	if crc16(data[:end]) != binary.LittleEndian.Uint16(data[end:]) {
		return 0, 0, invalid("somme de contrôle incorrecte")
	}
	return start, end, nil
}

// walk calls fn for every data message, in file order.
func walk(data []byte, fn func(message) error) error {
	pos, end, err := bounds(data)
	if err != nil {
		return err
	}
	var defs [16]*definition
	for pos < end {
		header := data[pos]
		pos++
		if header&0x80 == 0 && header&0x40 != 0 {
			if pos+5 > end {
				return invalid("définition tronquée")
			}
			d := &definition{order: binary.ByteOrder(binary.LittleEndian)}
			if data[pos+1] != 0 {
				d.order = binary.BigEndian
			}
			d.global = d.order.Uint16(data[pos+2:])
			n := int(data[pos+4])
			pos += 5
			if pos+3*n > end {
				return invalid("définition tronquée")
			}
			for i := 0; i < n; i++ {
				f := fieldDef{num: data[pos], size: data[pos+1], base: data[pos+2], off: d.size}
				d.fields = append(d.fields, f)
				d.size += int(f.size)
				pos += 3
			}
			if header&0x20 != 0 { // developer fields: only their size matters here
				if pos >= end {
					return invalid("définition tronquée")
				}
				n = int(data[pos])
				pos++
				if pos+3*n > end {
					return invalid("définition tronquée")
				}
				for i := 0; i < n; i++ {
					d.size += int(data[pos+1])
					pos += 3
				}
			}
			defs[header&0x0F] = d
			continue
		}
		local := header & 0x0F
		if header&0x80 != 0 { // compressed timestamp header
			local = (header >> 5) & 0x03
		}
		d := defs[local]
		if d == nil {
			return invalid("message sans définition")
		}
		if pos+d.size > end {
			return invalid("message tronqué")
		}
		if err := fn(message{def: d, offset: pos, data: data[pos : pos+d.size]}); err != nil {
			return err
		}
		pos += d.size
	}
	return nil
}

// Check reports whether data is one intact FIT file.
func Check(data []byte) error {
	return walk(data, func(message) error { return nil })
}

// Identity is the recording device a FIT file claims to come from.
// The serial number is deliberately not part of it.
type Identity struct {
	Manufacturer    uint16  `json:"manufacturer"`
	Product         uint16  `json:"product"`
	ProductName     string  `json:"product_name,omitempty"`
	SoftwareVersion *uint16 `json:"software_version,omitempty"` // hundredths: 2114 = 21.14
	HardwareVersion *uint8  `json:"hardware_version,omitempty"`
	Label           string  `json:"label,omitempty"` // shown to the user, never written to a file
}

// Info summarises what sync needs to know about an activity file.
type Info struct {
	FileType int // file_id.type, -1 when absent
	FileIDs  int
	FileID   Identity
	Creator  *Identity // device_info with device_index 0, nil when the file has none
	Start    time.Time // UTC, zero when unknown
	Elapsed  time.Duration
	Sport    int // -1 when absent
	SubSport int
	Sessions int
	Records  int
	// Session summary values, -1 when the file does not carry them.
	AvgHeartRate, AvgPower, AvgCadence int
}

func fitTime(v uint64) time.Time { return time.Unix(int64(v)+epoch, 0).UTC() }

func identity(m message, manufacturer, product, name byte) Identity {
	var id Identity
	if v, ok := m.value(manufacturer); ok {
		id.Manufacturer = uint16(v)
	}
	if v, ok := m.value(product); ok {
		id.Product = uint16(v)
	}
	id.ProductName = m.text(name)
	return id
}

// Inspect reads the identity and the time span of an activity.
func Inspect(data []byte) (*Info, error) {
	info := &Info{FileType: -1, Sport: -1, SubSport: -1, AvgHeartRate: -1, AvgPower: -1, AvgCadence: -1}
	var end time.Time
	var firstRecord, lastRecord uint64
	err := walk(data, func(m message) error {
		switch m.def.global {
		case mesgFileID:
			info.FileIDs++
			if v, ok := m.value(0); ok {
				info.FileType = int(v)
			}
			info.FileID = identity(m, 1, 2, 8)
		case mesgDeviceInfo:
			if idx, ok := m.value(0); !ok || idx != 0 {
				return nil
			}
			if info.Creator != nil && info.Creator.Product != 0 {
				return nil
			}
			id := identity(m, 2, 4, 27)
			if v, ok := m.value(5); ok {
				sv := uint16(v)
				id.SoftwareVersion = &sv
			}
			if v, ok := m.value(6); ok {
				hv := uint8(v)
				id.HardwareVersion = &hv
			}
			info.Creator = &id
		case mesgSession:
			info.Sessions++
			if v, ok := m.value(5); ok && info.Sport < 0 {
				info.Sport = int(v)
			}
			if v, ok := m.value(6); ok && info.SubSport < 0 {
				info.SubSport = int(v)
			}
			for num, dst := range map[byte]*int{16: &info.AvgHeartRate, 18: &info.AvgCadence, 20: &info.AvgPower} {
				if v, ok := m.value(num); ok && *dst < 0 {
					*dst = int(v)
				}
			}
			v, ok := m.value(2)
			if !ok {
				return nil
			}
			start := fitTime(v)
			if info.Start.IsZero() || start.Before(info.Start) {
				info.Start = start
			}
			stop := start
			if ms, ok := m.value(7); ok {
				stop = start.Add(time.Duration(ms) * time.Millisecond)
			}
			if stop.After(end) {
				end = stop
			}
		case mesgRecord:
			info.Records++
			if v, ok := m.value(253); ok {
				if firstRecord == 0 {
					firstRecord = v
				}
				lastRecord = v
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if info.Start.IsZero() && firstRecord != 0 { // no session message: fall back to the records
		info.Start, end = fitTime(firstRecord), fitTime(lastRecord)
	}
	if end.After(info.Start) {
		info.Elapsed = end.Sub(info.Start)
	}
	return info, nil
}

// Change is one field rewritten by Patch.
type Change struct {
	Field    string
	Old, New string
}

type patcher struct {
	out     []byte
	changes []Change
}

func (p *patcher) set(m message, prefix, label string, num, size, base byte, v uint64, required bool) error {
	f, ok := m.find(num)
	if !ok {
		if required {
			return i18n.Errorf("%w : champ %s.%s absent", ErrInvalid, prefix, label)
		}
		return nil
	}
	if f.size != size || f.base != base {
		return i18n.Errorf("%w : format inattendu pour %s.%s", ErrInvalid, prefix, label)
	}
	at := m.offset + f.off
	var old uint64
	switch size {
	case 1:
		old = uint64(p.out[at])
		p.out[at] = byte(v)
	case 2:
		old = uint64(m.def.order.Uint16(p.out[at:]))
		m.def.order.PutUint16(p.out[at:], uint16(v))
	}
	if old != v {
		p.changes = append(p.changes, Change{prefix + "." + label, fmt.Sprint(old), fmt.Sprint(v)})
	}
	return nil
}

func (p *patcher) setName(m message, prefix string, num byte, name string) error {
	f, ok := m.find(num)
	if !ok {
		return nil
	}
	if f.base != typeString {
		return i18n.Errorf("%w : format inattendu pour %s.product_name", ErrInvalid, prefix)
	}
	old := m.text(num)
	if len(name) >= int(f.size) { // a name that does not fit is dropped: the product number is what counts
		name = ""
	}
	at := m.offset + f.off
	clear(p.out[at : at+int(f.size)])
	copy(p.out[at:], name)
	if old != name {
		p.changes = append(p.changes, Change{prefix + ".product_name", old, name})
	}
	return nil
}

// Patch returns a copy of data whose file_id and creator device_info carry id.
// Only those fixed-width fields and the trailing CRC differ from the input.
func Patch(data []byte, id Identity) ([]byte, []Change, error) {
	p := &patcher{out: bytes.Clone(data)}
	software, hardware := uint64(0xFFFF), uint64(0xFF)
	if id.SoftwareVersion != nil {
		software = uint64(*id.SoftwareVersion)
	}
	if id.HardwareVersion != nil {
		hardware = uint64(*id.HardwareVersion)
	}
	fileIDs := 0
	err := walk(data, func(m message) error {
		switch m.def.global {
		case mesgFileID:
			fileIDs++
			if t, ok := m.value(0); !ok || t != FileTypeActivity {
				return i18n.Errorf("%w : ce n'est pas un fichier d'activité", ErrInvalid)
			}
			if err := p.set(m, "file_id", "manufacturer", 1, 2, typeUint16, uint64(id.Manufacturer), true); err != nil {
				return err
			}
			if err := p.set(m, "file_id", "product", 2, 2, typeUint16, uint64(id.Product), true); err != nil {
				return err
			}
			return p.setName(m, "file_id", 8, id.ProductName)
		case mesgDeviceInfo:
			if idx, ok := m.value(0); !ok || idx != 0 {
				return nil // sensors keep their own identity
			}
			prefix := i18n.T("device_info[créateur]")
			for _, f := range []struct {
				label           string
				num, size, base byte
				v               uint64
			}{
				{"manufacturer", 2, 2, typeUint16, uint64(id.Manufacturer)},
				{"product", 4, 2, typeUint16, uint64(id.Product)},
				{"software_version", 5, 2, typeUint16, software},
				{"hardware_version", 6, 1, typeUint8, hardware},
			} {
				if err := p.set(m, prefix, f.label, f.num, f.size, f.base, f.v, false); err != nil {
					return err
				}
			}
			return p.setName(m, prefix, 27, id.ProductName)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if fileIDs != 1 {
		return nil, nil, i18n.Errorf("%w : %d message(s) file_id au lieu d'un seul", ErrInvalid, fileIDs)
	}
	end := len(p.out) - 2
	binary.LittleEndian.PutUint16(p.out[end:], crc16(p.out[:end]))
	if err := Check(p.out); err != nil {
		return nil, nil, err
	}
	return p.out, merge(p.changes), nil
}

// merge collapses repeated messages (a device writes its device_info several times).
func merge(in []Change) []Change {
	var out []Change
	seen := map[Change]bool{}
	for _, c := range in {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

var crcTable = [16]uint16{
	0x0000, 0xCC01, 0xD801, 0x1400, 0xF001, 0x3C00, 0x2800, 0xE401,
	0xA001, 0x6C00, 0x7800, 0xB401, 0x5000, 0x9C01, 0x8801, 0x4400,
}

func crc16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		tmp := crcTable[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ crcTable[b&0xF]
		tmp = crcTable[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ crcTable[(b>>4)&0xF]
	}
	return crc
}
