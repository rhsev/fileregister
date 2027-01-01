#!/bin/zsh
# make-fileref-app — builds "Open Original.app", which opens the original of a
# .ref placeholder on a double-click.
#
#   make-fileref-app.sh <folder>
#
# The app declares the type of .ref files and passes the placeholders it is
# given to fileref-open.sh in this folder, so the folder has to stay where it
# is. It is built and signed (ad hoc) on this Mac with the tools macOS brings.
# `make install-fileref-app` builds it into ~/Applications and registers it.

set -eu

QA="${0:A:h}"
[[ $# == 1 && -d "$1" ]] || { print -r -- "usage: $0 <folder>" >&2; exit 2 }
app="${1:A}/Open Original.app"

# The script's path as an AppleScript string.
opener="${QA//\\/\\\\}/fileref-open.sh"
opener="${opener//\"/\\\"}"

rm -rf "$app"
osacompile -o "$app" - <<EOS
on open theFiles
	set cmd to "/bin/sh " & quoted form of "$opener"
	repeat with f in theFiles
		set cmd to cmd & " " & quoted form of POSIX path of f
	end repeat
	-- fileref-open.sh shows its own message when something fails.
	try
		do shell script cmd
	end try
end open

on run
	display dialog "This app opens the original of a .ref placeholder. Double-click a placeholder in the Finder." with title "Open Original" buttons {"OK"} default button 1
end run
EOS

plist="$app/Contents/Info.plist"
plutil -replace CFBundleIdentifier -string com.rhsev.fileref-open "$plist"
plutil -replace LSUIElement -bool true "$plist"
plutil -replace CFBundleDocumentTypes -json '[{
  "CFBundleTypeName": "File Reference",
  "CFBundleTypeRole": "Viewer",
  "LSHandlerRank": "Owner",
  "LSItemContentTypes": ["com.rhsev.fileref"]
}]' "$plist"
plutil -replace UTExportedTypeDeclarations -json '[{
  "UTTypeIdentifier": "com.rhsev.fileref",
  "UTTypeDescription": "File Reference",
  "UTTypeConformsTo": ["net.daringfireball.markdown", "public.plain-text"],
  "UTTypeTagSpecification": {"public.filename-extension": ["ref"]}
}]' "$plist"
# The plist changed after osacompile signed the app.
codesign --force --sign - "$app" 2>/dev/null
codesign --verify --strict "$app"
print -r -- "$app"
