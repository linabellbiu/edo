# 只管理指定目录中的 EDO 文件。所有网关配置和证书仅留在远端。
set -eu
set +x
umask 077
dir=$1
id=$2
host=$3
action=$4
cd "$dir"
[ "$(pwd -P)" = "$dir" ] || exit 42
exec 9<.
flock -n 9
stem="edo-$id"
conf="$stem.conf"
crt="$stem.crt"
key="$stem.key"
manifest="$stem.sha256"
files="$conf $crt $key $manifest"
for f in $files; do
  [ ! -L "$f" ] || exit 42
  [ ! -e "$f" ] || [ -f "$f" ] || exit 42
done

checksum() {
  sha256sum "$conf" || return 1
  if [ -e "$crt" ] || [ -e "$key" ]; then sha256sum "$crt" "$key" || return 1; fi
}

if [ -f "$conf" ]; then
  [ "$(head -n 1 "$conf")" = "# EDO $id $host" ] || exit 42
  [ -f "$manifest" ] || exit 42
  actual=$(checksum) || exit 42
  [ "$actual" = "$(cat "$manifest")" ] || exit 42
else
  for f in $files; do [ ! -e "$f" ] || exit 42; done
  [ "$action" != remove ] || exit 0
fi

# 把更换前后的文件放在同一文件系统中。校验及重载失败时撤销当前操作。
stage=$(mktemp -d .edo-XXXXXXXX)
installed=0
committed=0
finish() {
  if [ "$committed" = 0 ]; then
    for f in $files; do
      if [ -f "$stage/old-$f" ]; then
        mv -f "$stage/old-$f" "$f" || exit 43
      elif [ "$installed" = 1 ]; then
        rm -f "$f" || exit 43
      fi
    done
  fi
  rm -rf "$stage"
}
trap finish EXIT
trap 'exit 44' HUP INT TERM
if [ "$action" != remove ]; then
  tar -xf - -C "$stage"
  [ -s "$stage/$conf" ]
  if [ "$action" = tls ]; then [ -s "$stage/$crt" ] && [ -s "$stage/$key" ] || exit 45; fi
fi
for f in $files; do
  if [ -f "$f" ]; then mv "$f" "$stage/old-$f"; fi
done
installed=1
if [ "$action" != remove ]; then
  for f in $files; do
    if [ -f "$stage/$f" ]; then mv "$stage/$f" "$f"; fi
  done
  checksum >"$manifest"
fi

nginx -t -q </dev/null 9<&- || exit 46
if [ "$action" != remove ]; then
  # 确认 include 生效，且没有其他文件声明同一 server_name。
  { nginx -T </dev/null 9<&- 2>/dev/null && echo "__EDO_CONFIG_DONE__"; } |
    awk -v file="$dir/$conf" -v host="$host" '
      $0 == "__EDO_CONFIG_DONE__" { ok=1 }
      $0 == "# configuration file " file ":" { loaded=1 }
      {
        sub(/#.*/, ""); gsub(/[;"\047{}]/, " & ")
        for(i=1;i<=NF;i++) {
          if ($i == ";") { checking=0; continue }
          if ($i == "server_name") { checking=1; continue }
          if (checking && tolower($i) == host) { names++ }
        }
      }
      END { if (!ok || !loaded || names!=1) exit 1 }
    ' || exit 42
fi
nginx -s reload </dev/null 9<&- || exit 47
committed=1
