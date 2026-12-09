#!/bin/bash

# deb's postrm ($1 remove, purge, upgrade, ...) or rpm's %postun ($1 the count left: 0 on erase). The repository
# goes on purge or erase; electron-builder's after-remove, below, runs on removal alone, since rpm runs an
# upgrade's %postun after the new version's %post, and its update-alternatives --remove would take the new link.
case "$1" in
    purge) rm -f /etc/apt/sources.list.d/dbselect.sources /usr/share/keyrings/dbselect.asc ;;
    0) rm -f /etc/yum.repos.d/dbselect.repo ;;
esac
case "$1" in
    remove | abort-install | 0) ;;
    *) exit 0 ;;
esac

# Delete the link to the binary
# update-alternatives --remove <name> <path>: 'path' must be the registered alternative binary,
# not the generic symlink — see https://man7.org/linux/man-pages/man1/update-alternatives.1.html
if type update-alternatives >/dev/null 2>&1; then
    update-alternatives --remove '${executable}' '/opt/${sanitizedProductName}/${executable}'
else
    rm -f '/usr/bin/${executable}'
fi

APPARMOR_PROFILE_DEST='/etc/apparmor.d/${executable}'

# Remove and unload apparmor profile.
if [ -f "$APPARMOR_PROFILE_DEST" ]; then
  # Unload the profile from the running kernel before deleting the file so the
  # policy is not left enforced until the next reboot.  Mirror the chroot guard
  # used in the after-install script — live AppArmor operations are not
  # meaningful inside a chroot.
  # https://wiki.debian.org/AppArmor/HowToUse
  if apparmor_status --enabled > /dev/null 2>&1; then
    if ! { [ -x '/usr/bin/ischroot' ] && /usr/bin/ischroot; } && hash apparmor_parser 2>/dev/null; then
      apparmor_parser --remove "$APPARMOR_PROFILE_DEST" || true
    fi
  fi
  rm -f "$APPARMOR_PROFILE_DEST"
fi
