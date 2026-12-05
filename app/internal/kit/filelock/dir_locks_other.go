//go:build !windows

package filelock

// FindLockingProcesses 查询正在占用指定文件或目录的进程列表（非 Windows 平台委托至 InspectFileLocks）
func FindLockingProcesses(targetPath string) ([]LockerProcess, error) {
	return InspectFileLocks(targetPath)
}
