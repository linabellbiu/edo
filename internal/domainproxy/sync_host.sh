# 只操作指定目标的证书、私钥和校验清单，拒绝覆盖人工文件。
set -eu
set +x
umask 077
id=$1
crt=$2
key=$3
kind=$4
cdir=$(dirname "$crt")
kdir=$(dirname "$key")
manifest="$cdir/.edo-tls-$id.sha256"
for dir in "$cdir" "$kdir"; do
  [ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 42
  mode=$(stat -c %a "$dir")
  case "$mode" in *2|*3|*6|*7) exit 42;; esac
done
exec 8<"$cdir"
flock -n 8
if [ "$kdir" != "$cdir" ]; then
  exec 9<"$kdir"
  flock -n 9
fi
for file in "$crt" "$key" "$manifest"; do
  [ ! -L "$file" ] || exit 42
  [ ! -e "$file" ] || [ -f "$file" ] || exit 42
done
checksum() {
  printf '# EDO %s\n' "$id"
  sha256sum "$crt" "$key"
}
existing=0
if [ -f "$manifest" ]; then
  actual=$(checksum) || exit 42
  [ "$actual" = "$(cat "$manifest")" ] || exit 42
  existing=1
else
  [ ! -e "$crt" ] && [ ! -e "$key" ] || exit 42
fi

# 跨文件系统也在每个目标目录中完成单文件替换，失败时恢复旧文件。
staged=$(mktemp -d "$cdir/.edo-tls-XXXXXXXX")
kstage=
committed=0
restore() {
  if [ -e "$2" ]; then
    if [ "$existing" = 1 ]; then
      if [ ! "$1" -ef "$2" ]; then mv -f "$2" "$1" || exit 43; fi
    elif [ "$1" -ef "$2" ]; then
      rm -f "$1" || exit 43
    fi
  fi
}
finish() {
  if [ "$committed" = 0 ]; then
    if [ "$existing" = 1 ]; then
      restore "$crt" "$staged/prev.crt"
      if [ -n "$kstage" ]; then restore "$key" "$kstage/prev.key"; fi
      restore "$manifest" "$staged/prev.sha256"
    else
      restore "$crt" "$staged/cert.pem"
      if [ -n "$kstage" ]; then restore "$key" "$kstage/key.pem"; fi
      restore "$manifest" "$staged/new.sha256"
    fi
  fi
  rm -rf "$staged"
  if [ -n "$kstage" ]; then rm -rf "$kstage"; fi
}
trap finish EXIT
trap 'exit 44' HUP INT TERM
kstage=$(mktemp -d "$kdir/.edo-tls-XXXXXXXX")
tar -xf - -C "$staged"
[ -s "$staged/cert.pem" ] && [ -s "$staged/key.pem" ] || exit 45
mv "$staged/key.pem" "$kstage/key.pem"
chmod 600 "$staged/cert.pem" "$kstage/key.pem"
if [ "$existing" = 1 ]; then
  ln "$crt" "$staged/prev.crt"
  ln "$key" "$kstage/prev.key"
  ln "$manifest" "$staged/prev.sha256"
  mv -f "$staged/cert.pem" "$crt"
  mv -f "$kstage/key.pem" "$key"
  checksum >"$staged/new.sha256"
  mv -f "$staged/new.sha256" "$manifest"
else
  ln "$staged/cert.pem" "$crt"
  ln "$kstage/key.pem" "$key"
  checksum >"$staged/new.sha256"
  ln "$staged/new.sha256" "$manifest"
fi
if [ "$kind" = nginx ]; then
  nginx -t -q </dev/null 8<&- 9<&- || exit 46
  nginx -s reload </dev/null 8<&- 9<&- || exit 47
fi
committed=1
