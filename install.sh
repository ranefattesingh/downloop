#!/bin/sh
# Installs Sluice for the current user. No root needed. `./install.sh --uninstall` removes it.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
share=${XDG_DATA_HOME:-$HOME/.local/share}
app=$share/sluice-app
bin=$HOME/.local/bin
if [ "${1:-}" = "--uninstall" ]; then
  rm -rf "$app"
  rm -f "$bin/sluice" "$share/applications/sluice.desktop" "$share/icons/hicolor/256x256/apps/sluice.png"
  echo "Sluice is removed. Your download list and settings are still in $share/sluice"
  exit 0
fi
command -v python3 >/dev/null || { echo "Python 3.11 or newer is needed." >&2; exit 1; }
rm -rf "$app"
mkdir -p "$app" "$bin" "$share/applications" "$share/icons/hicolor/256x256/apps"
cp -R "$here/sluice" "$here/extension" "$app/"
find "$app" -name __pycache__ -type d -prune -exec rm -rf {} +
py=$(command -v python3)
if ! "$py" -c 'import PySide6.QtWidgets, PySide6.QtSvg' 2>/dev/null; then
  echo "Installing the Qt toolkit into $app/venv"
  "$py" -m venv "$app/venv"
  "$app/venv/bin/pip" install --quiet 'PySide6-Essentials>=6.6'
  py=$app/venv/bin/python
fi
cat > "$bin/sluice" <<EOF
#!/bin/sh
PYTHONPATH="$app" exec "$py" -m sluice "\$@"
EOF
chmod +x "$bin/sluice"
sed "s|^Exec=sluice|Exec=$bin/sluice|" "$here/packaging/sluice.desktop" > "$share/applications/sluice.desktop"
cp "$here/packaging/sluice.png" "$share/icons/hicolor/256x256/apps/sluice.png"
echo "Installed. Start Sluice from your app menu or with: $bin/sluice"
echo "Browser extension folder: $app/extension"
