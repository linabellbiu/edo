package systemmetrics

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func historyNodeID(host, listener string) string {
	digest := sha256.Sum256([]byte(host + "\x00" + listener))
	return fmt.Sprintf("%x", digest[:12])
}

func (s *Service) historyIdentity(hostname, listener string) (string, *os.File) {
	project, directory := os.Getenv("EDO_SYSTEM_METRICS_PROJECT"), os.Getenv("EDO_CONTAINER_DATA_DIRECTORY")
	if project == "" || !filepath.IsAbs(directory) {
		return historyNodeID(hostname, listener), nil
	}
	scope := historyNodeID(project, listener)
	path := filepath.Join(directory, ".system-metrics-"+scope+".id")
	id, file, err := persistentHistoryIdentity(path, scope)
	if err == nil {
		return id, file
	}
	// 共享数据目录的其他副本沿用各自主机名，不与已在采样的节点合并。
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		s.logger.Warn("监控节点标识暂不可用，使用本次容器身份", "operation", "system_metrics_history_identity", "err", err)
	}
	return historyNodeID(scope+"\x00"+hostname, listener), nil
}

// 标识只在容器重建时复用。随采集进程持有文件锁，进程退出后由系统自动释放。
func persistentHistoryIdentity(path, scope string) (string, *os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return "", nil, err
	}
	var info os.FileInfo
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
		info, err = file.Stat()
	}
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("监控节点标识文件类型不正确")
	}
	var seed [16]byte
	if err == nil {
		switch info.Size() {
		case 0:
			rand.Read(seed[:])
			if _, err = file.Write(seed[:]); err == nil {
				err = file.Sync()
			}
		case int64(len(seed)):
			_, err = io.ReadFull(file, seed[:])
		default:
			err = errors.New("监控节点标识文件长度不正确")
		}
	}
	if err != nil {
		_ = file.Close()
		return "", nil, err
	}
	return historyNodeID(scope, string(seed[:])), file, nil
}
