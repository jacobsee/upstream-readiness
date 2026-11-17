#!/bin/sh
# ssh exits with "No user exists for uid" when the current UID has no
# passwd entry, which is the normal case under OpenShift's arbitrary
# UIDs. Give that UID an entry through nss_wrapper. The plugins build
# every command's environment from os.Environ(), so git's ssh inherits it.
set -eu

uid=$(id -u)
gid=$(id -g)

if ! getent passwd "$uid" >/dev/null 2>&1; then
  dir=$(mktemp -d)
  cp /etc/passwd "$dir/passwd"
  cp /etc/group "$dir/group"
  printf 'plugin:x:%s:%s:plugin:/tmp:/bin/sh\n' "$uid" "$gid" >>"$dir/passwd"
  if ! getent group "$gid" >/dev/null 2>&1; then
    printf 'plugin:x:%s:\n' "$gid" >>"$dir/group"
  fi
  export NSS_WRAPPER_PASSWD="$dir/passwd"
  export NSS_WRAPPER_GROUP="$dir/group"
  export LD_PRELOAD=libnss_wrapper.so
fi

exec "$@"
