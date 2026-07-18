//go:build !windows

package rag

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// mmapFile mappe un fichier en mémoire via l'appel système mmap POSIX.
// Utilisé par les plateformes Unix : Linux, macOS, Android (Termux), FreeBSD.
// Le fichier doit être ouvert en RDWR et la taille déjà ajustée.
func mmapFile(file *os.File, fileSize int64) ([]byte, error) {
	data, err := unix.Mmap(
		int(file.Fd()), 0, int(fileSize),
		unix.PROT_READ|unix.PROT_WRITE,
		unix.MAP_SHARED,
	)
	if err != nil {
		return nil, fmt.Errorf("vectorstore mmap: %w", err)
	}
	return data, nil
}

// munmapData libère la région mémoire mappée par mmapFile.
func munmapData(data []byte) error {
	return unix.Munmap(data)
}
