//go:build windows

package replica

import "syscall"

// fileLock holds a file open with sharing disabled, so no other process can
// open it. Windows releases it when the process exits, however it exits.
type fileLock struct{ h syscall.Handle }

const errSharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION

func lockFile(path string) (*fileLock, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if err == errSharingViolation {
			return nil, ErrInUse
		}
		return nil, err
	}
	return &fileLock{h: h}, nil
}

func (l *fileLock) unlock() { syscall.CloseHandle(l.h) }
