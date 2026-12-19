package composeconfig

import (
	"errors"
	"fmt"
)

// ProjectLockScript 在调用方已核验的 state 目录内使用标准 flock。
// 锁文件保留原 inode；不通过删除文件或 EXIT trap 释放锁，避免中断残留和并发换锁。
func ProjectLockScript(waitSeconds, busyExit int) (string, error) {
	if waitSeconds < 0 || waitSeconds > 3600 || busyExit < 1 || busyExit > 255 {
		return "", errors.New("Compose 发布锁参数无效")
	}
	return fmt.Sprintf(`lock="$state/active.lock"
if [ -L "$lock" ] || { [ -e "$lock" ] && [ ! -f "$lock" ]; }; then
 printf 'Compose 发布锁路径不是普通文件；旧版锁目录需核对执行状态后清理。\n' >&2
 exit 74
fi
if ! command -v flock >/dev/null 2>&1; then
 printf '执行环境缺少 flock 文件锁工具，请配置该工具后重试。\n' >&2
 exit 74
fi
if ! (exec 9>>"$lock"); then
 printf '无法打开 Compose 发布锁文件，请检查目录权限和可用空间。\n' >&2
 exit 74
fi
exec 9>>"$lock"
case "$(flock --help 2>&1 || :)" in
 BusyBox*) edo_busybox_flock=1 ;;
 *) edo_busybox_flock=0 ;;
esac
edo_try_project_lock() {
 if [ "$edo_busybox_flock" = 0 ]; then
  flock --exclusive --nonblock --conflict-exit-code 75 9
  return $?
 fi
 # BusyBox 只有静默退出 1 表示竞争。无效描述符等错误也可能返回 1，但会输出诊断。
 if edo_lock_error=$(flock -xn 9 2>&1); then
  return 0
 else
  edo_lock_status=$?
  if [ "$edo_lock_status" = 1 ] && [ -z "$edo_lock_error" ]; then return 75; fi
  return 74
 fi
}
edo_wait_project_lock() {
 if [ "$edo_busybox_flock" = 0 ]; then
  flock --exclusive --timeout "$1" --conflict-exit-code 75 9
  return $?
 fi
 # BusyBox 不支持超时参数。始终在原描述符上尝试加锁，不启动可能残留的阻塞进程。
 edo_lock_ticks=$(($1 * 4))
 while [ "$edo_lock_ticks" -gt 0 ]; do
  sleep 0.25 || return 74
  if edo_try_project_lock; then return 0; else edo_lock_status=$?; fi
  [ "$edo_lock_status" = 75 ] || return 74
  edo_lock_ticks=$((edo_lock_ticks - 1))
 done
 return 75
}
if edo_try_project_lock; then
 :
else
 edo_lock_status=$?
 if [ "$edo_lock_status" != 75 ]; then
  printf '无法取得 Compose 文件锁，请检查锁工具和文件系统支持。\n' >&2
  exit 74
 fi
 if [ %d -eq 0 ]; then
  printf '同一 Compose 项目正在执行其他操作，请等待其结束后重试。\n' >&2
  exit %d
 fi
 printf '同一 Compose 项目正在执行其他操作，正在等待发布锁释放。\n'
 if edo_wait_project_lock %d; then
  :
 else
  edo_lock_status=$?
  if [ "$edo_lock_status" = 75 ]; then
   printf '等待同一 Compose 项目发布锁超时，请核对仍在执行的任务。\n' >&2
   exit %d
  fi
  printf '等待 Compose 文件锁失败，请检查锁工具和文件系统支持。\n' >&2
  exit 74
 fi
fi
`, waitSeconds, busyExit, waitSeconds, busyExit), nil
}
