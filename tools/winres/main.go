// Command winres writes the Windows resources of mw2garmin (icon and version
// information) as an object file that "go build" links into the executables,
// and checks that a built executable carries them. It also draws the same
// icon for the Windows installer and for the macOS application.
//
//	go run . -version 0.4.0 -out ../../rsrc_windows_amd64.syso
//	go run . -version 0.4.0 -check ../../dist/mw2garmin-gui.exe
//	go run . -ico ../../dist/mw2garmin.ico
//	go run . -iconset /tmp/mw2garmin.iconset
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

// Gio shows the icon of this resource ID in the title bar and the taskbar.
const iconID = winres.ID(1)

func main() {
	ver := flag.String("version", "", "version of the program, e.g. 0.4.0")
	out := flag.String("out", "", "object file to write")
	preview := flag.String("png", "", "also write the icon as a PNG file")
	check := flag.String("check", "", "executable to check instead of writing anything")
	ico := flag.String("ico", "", "file to write the Windows icon to, for the installer")
	iconset := flag.String("iconset", "", "folder to write the macOS icon to, for iconutil")
	flag.Parse()
	err := run(*ver, *out, *preview, *check)
	if err == nil && *ico != "" {
		err = writeIco(*ico)
	}
	if err == nil && *iconset != "" {
		err = writeIconset(*iconset)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

func run(ver, out, preview, check string) error {
	if out == "" && preview == "" && check == "" {
		return nil
	}
	if ver == "" {
		return errors.New("-version is required")
	}
	if check != "" {
		return verify(check, ver)
	}
	if preview != "" {
		if err := writeFile(preview, func(f *os.File) error { return png.Encode(f, draw(256, 1)) }); err != nil {
			return err
		}
	}
	if out == "" {
		return nil
	}

	icon, err := windowsIcon()
	if err != nil {
		return err
	}
	rs := &winres.ResourceSet{}
	if err := rs.SetIcon(iconID, icon); err != nil {
		return err
	}

	var vi version.Info
	vi.SetFileVersion(ver)
	vi.SetProductVersion(ver)
	for _, s := range [][2]string{ // a slice: the file must not change from one run to the next
		{version.ProductName, appName},
		{version.FileDescription, appName}, // what the taskbar and the task manager show
		{version.InternalName, "mw2garmin"},
		{version.ProductVersion, ver},
		{version.FileVersion, ver},
		{version.Comments, "https://github.com/cavanierc/mw2garmin"},
	} {
		if err := vi.Set(version.LangDefault, s[0], s[1]); err != nil {
			return err
		}
	}
	rs.SetVersionInfo(vi)

	return writeFile(out, func(f *os.File) error { return rs.WriteObject(f, winres.ArchAMD64) })
}

func windowsIcon() (*winres.Icon, error) {
	var images []image.Image
	for _, size := range []int{256, 128, 64, 48, 32, 24, 16} {
		images = append(images, draw(size, 1))
	}
	return winres.NewIconFromImages(images)
}

func writeIco(path string) error {
	icon, err := windowsIcon()
	if err != nil {
		return err
	}
	return writeFile(path, func(f *os.File) error { return icon.SaveICO(f) })
}

func writeFile(path string, write func(*os.File) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := write(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// verify fails unless the executable carries the icon and this version.
func verify(path, ver string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rs, err := winres.LoadFromEXE(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := rs.GetIcon(iconID); err != nil {
		return fmt.Errorf("%s: no icon: %w", path, err)
	}
	var found string
	rs.WalkType(winres.RT_VERSION, func(_ winres.Identifier, _ uint16, data []byte) bool {
		if vi, err := version.FromBytes(data); err == nil {
			found = vi.Table().GetMainTranslation()[version.ProductVersion]
		}
		return false
	})
	if found != ver {
		return fmt.Errorf("%s: version %q in the file, %q expected", path, found, ver)
	}
	return nil
}

type point struct{ x, y float64 }

func (p point) sub(q point) point { return point{p.x - q.x, p.y - q.y} }
func (p point) len() float64      { return math.Hypot(p.x, p.y) }

// stroke is the distance from p to the segment ab, drawn with the given width.
func stroke(p, a, b point, width float64) float64 {
	ap, ab := p.sub(a), b.sub(a)
	t := math.Max(0, math.Min(1, (ap.x*ab.x+ap.y*ab.y)/(ab.x*ab.x+ab.y*ab.y)))
	return p.sub(point{a.x + t*ab.x, a.y + t*ab.y}).len() - width/2
}

// The icon, in a unit square: a bike wheel and an arrow pointing away from it,
// white on a blue tile.
var (
	blueTop    = [3]float64{0x3b, 0x86, 0xf7}
	blueBottom = [3]float64{0x1a, 0x5c, 0xd6}
	hub        = point{0.31, 0.5}
	tail       = point{0.6, 0.5}
	tip        = point{0.86, 0.5}
)

// appName is what the installed application is called on screen: appName in
// ../../main.go.
const appName = "MyWhoosh to Garmin"

const (
	line     = 0.08
	tileHalf = 0.47 // half the side of the tile
)

// shade returns the colour of one point of the icon and whether it is inside
// the tile.
func shade(p point) (rgb [3]float64, inside bool) {
	// rounded tile
	const half, radius = tileHalf, 0.2
	q := point{math.Max(math.Abs(p.x-0.5)-(half-radius), 0), math.Max(math.Abs(p.y-0.5)-(half-radius), 0)}
	if q.len() > radius {
		return rgb, false
	}
	for i := range rgb {
		rgb[i] = blueTop[i] + (blueBottom[i]-blueTop[i])*p.y
	}
	const head = 0.14
	arrow := math.Min(stroke(p, tail, tip, line),
		math.Min(stroke(p, tip, point{tip.x - head, tip.y - head}, line), stroke(p, tip, point{tip.x - head, tip.y + head}, line)))
	spoke := p.sub(hub).len()
	wheel := math.Min(math.Abs(spoke-0.18)-line/2, spoke-0.05)
	if math.Min(arrow, wheel) <= 0 {
		return [3]float64{255, 255, 255}, true
	}
	return rgb, true
}

// macTile is the share of a macOS icon that its tile covers: the system's own
// icons leave that margin, and a full-size tile looks too big next to them.
const macTile = 824.0 / 1024

// writeIconset writes the sizes "iconutil -c icns" expects.
func writeIconset(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, points := range []int{16, 32, 128, 256, 512} {
		for scale, suffix := range map[int]string{1: "", 2: "@2x"} {
			name := fmt.Sprintf("icon_%dx%d%s.png", points, points, suffix)
			img := draw(points*scale, macTile/(2*tileHalf))
			if err := writeFile(filepath.Join(dir, name), func(f *os.File) error { return png.Encode(f, img) }); err != nil {
				return err
			}
		}
	}
	return nil
}

// draw renders the icon, each pixel averaged over a grid of samples. zoom
// shrinks the drawing around the centre of the image.
func draw(size int, zoom float64) image.Image {
	const grid = 8
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var sum [3]float64
			var hits int
			for sy := range grid {
				for sx := range grid {
					p := point{(float64(x) + (float64(sx)+0.5)/grid) / float64(size), (float64(y) + (float64(sy)+0.5)/grid) / float64(size)}
					p = point{0.5 + (p.x-0.5)/zoom, 0.5 + (p.y-0.5)/zoom}
					if rgb, ok := shade(p); ok {
						hits++
						for i := range sum {
							sum[i] += rgb[i]
						}
					}
				}
			}
			if hits == 0 {
				continue
			}
			n := float64(hits)
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(sum[0]/n + 0.5), G: uint8(sum[1]/n + 0.5), B: uint8(sum[2]/n + 0.5),
				A: uint8(255*n/(grid*grid) + 0.5),
			})
		}
	}
	return img
}
