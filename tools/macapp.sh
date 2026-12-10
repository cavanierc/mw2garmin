#!/bin/sh
# Builds the macOS application, NAME.app, around the window program.
# With DISK_IMAGE, also the disk image it is installed from.
# Run from the repository root, on macOS:
#   sh tools/macapp.sh NAME VERSION OLDEST_MACOS WINDOW_PROGRAM FOLDER [DISK_IMAGE]
set -eu

name=$1 version=$2 oldest=$3 program=$4 app=$5/$1.app image=${6:-}

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$program" "$app/Contents/MacOS/mw2garmin-gui"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(cd tools/winres && go run . -iconset "$work/mw2garmin.iconset")
iconutil -c icns -o "$app/Contents/Resources/mw2garmin.icns" "$work/mw2garmin.iconset"

cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>$name</string>
	<key>CFBundleDisplayName</key>
	<string>$name</string>
	<key>CFBundleIdentifier</key>
	<string>io.github.cavanierc.mw2garmin</string>
	<key>CFBundleExecutable</key>
	<string>mw2garmin-gui</string>
	<key>CFBundleIconFile</key>
	<string>mw2garmin</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleShortVersionString</key>
	<string>$version</string>
	<key>CFBundleVersion</key>
	<string>$version</string>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleLocalizations</key>
	<array>
		<string>en</string>
		<string>fr</string>
	</array>
	<key>LSMinimumSystemVersion</key>
	<string>$oldest</string>
	<key>LSApplicationCategoryType</key>
	<string>public.app-category.healthcare-fitness</string>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
PLIST
plutil -lint -s "$app/Contents/Info.plist"

# Ad hoc, without an Apple developer identity: seals Info.plist and the icon
# with the program.
codesign --force --sign - --identifier io.github.cavanierc.mw2garmin "$app"
codesign --verify --strict "$app"

[ -n "$image" ] || exit 0
mkdir "$work/image"
cp -R "$app" "$work/image/"
ln -s /Applications "$work/image/Applications"
# hdiutil fails at times with "Resource busy" on GitHub's build machines
for try in 1 2 3 4; do
	if hdiutil create -quiet -ov -volname "$name" -srcfolder "$work/image" -format UDZO "$image"; then
		exit 0
	fi
	sleep 10
done
exit 1
