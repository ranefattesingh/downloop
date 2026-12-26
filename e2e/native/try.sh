#!/bin/sh
# Runs in a container: opens the real window on a virtual screen, hands it a link, takes a picture.
export LANEHAUL_HOME=/tmp/h HOME=/tmp GDK_BACKEND=x11 LIBGL_ALWAYS_SOFTWARE=1 WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1 DISPLAY=:9
Xvfb :9 -screen 0 1200x760x24 >/dev/null 2>&1 &
sleep 1
exec dbus-run-session -- sh -c '
  /app/lanehaul >/tmp/log 2>&1 & p=$!
  sleep 6
  /app/lanehaul https://example.org/file.zip || { echo "FAILED: handing over a link"; cat /tmp/log; exit 1; }
  sleep 3
  import -window root /out/native-'"$1"'.png
  kill -0 $p || { echo "FAILED: the window closed"; head -30 /tmp/log; exit 1; }
  kill $p; wait $p || { echo "FAILED: exit code $?"; head -30 /tmp/log; exit 1; }
  echo "native window on '"$1"': ok"'
