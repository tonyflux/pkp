#!/bin/sh
set -e
if command -v update-mime-database >/dev/null 2>&1; then
  update-mime-database /usr/share/mime
fi
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor
fi
if command -v apparmor_parser >/dev/null 2>&1 && [ -r /sys/kernel/security/apparmor/profiles ] && [ -e /etc/apparmor.d/abi/4.0 ]; then
  apparmor_parser -r /etc/apparmor.d/pkp || echo 'Warning: could not load AppArmor profile /etc/apparmor.d/pkp.' >&2
fi
