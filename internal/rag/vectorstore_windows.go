//go:build windows

package rag

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// mmapFile mappe un fichier en mémoire via les appels Windows
// CreateFileMapping + MapViewOfFile.
// Le fichier doit être ouvert en RDWR et la taille déjà ajustée.
func mmapFile(file *os.File, fileSize int64) ([]byte, error) {
	h, err := windows.CreateFileMapping(
		windows.Handle(file.Fd()),
		nil,
		windows.PAGE_READWRITE,
		uint32(fileSize>>32),
		uint32(fileSize),
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("vectorstore CreateFileMapping: %w", err)
	}
	defer windows.CloseHandle(h)

	addr, err := windows.MapViewOfFile(
		h,
		windows.FILE_MAP_READ|windows.FILE_MAP_WRITE,
		0, 0, uintptr(fileSize),
	)
	if err != nil {
		return nil, fmt.Errorf("vectorstore MapViewOfFile: %w", err)
	}

	data := unsafe.Slice((*byte)(unsafe.Pointer(addr)), int(fileSize))
	return data, nil
}

// munmapData libère la région mémoire mappée par mmapFile.
func munmapData(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	return windows.UnmapViewOfFile(uintptr(unsafe.Pointer(&data[0])))
}
