package rag

import (
	"fmt"
	"os"
)

const vectorDim = 768        // dimension de nomic-embed-text
const vectorBytesPerDim = 2  // half-precision (binary16)

// VectorStore manages a memory-mapped binary file of half-precision vectors.
// Format: sequential uint16s (binary16 IEEE 754), vecCount × vectorDim, little-endian.
// Total file size = vecCount * vectorDim * 2 bytes.
// Gain mémoire : 50% par rapport à float32 (inchangé pour les performances cosinus).
type VectorStore struct {
	data  []byte // mmap'd region (2 bytes per dimension, half-precision)
	count int
	file  *os.File
}

// OpenOrCreateVectorStore opens an existing binary file or creates one
// with the given capacity. All vectors stored as half-precision (binary16).
// Le mmap lui-même est délégué à la fonction platform-specific mmapFile().
func OpenOrCreateVectorStore(path string, expectedCount int) (*VectorStore, error) {
	fileSize := int64(expectedCount * vectorDim * vectorBytesPerDim)

	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return nil, fmt.Errorf("vectorstore open: %w", err)
	}

	fi, _ := file.Stat()
	if fi.Size() < fileSize {
		if err := file.Truncate(fileSize); err != nil {
			file.Close()
			return nil, fmt.Errorf("vectorstore truncate: %w", err)
		}
	} else {
		fileSize = fi.Size()
	}

	data, err := mmapFile(file, fileSize)
	if err != nil {
		file.Close()
		return nil, err
	}

	actualCount := int(fileSize) / (vectorDim * vectorBytesPerDim)

	return &VectorStore{data: data, count: actualCount, file: file}, nil
}

// VecRaw retourne le bloc brut (half-precision, 2×vectorDim octets) du vecteur i.
// Zero-copy — pointe directement dans le mmap.
// Utilisé par CosineSimilarityHalf pour éviter toute allocation float32.
func (vs *VectorStore) VecRaw(i int) []byte {
	if i < 0 || i >= vs.count {
		return nil
	}
	offset := i * vectorDim * vectorBytesPerDim
	return vs.data[offset : offset+vectorDim*vectorBytesPerDim]
}

// VecFloat32 convertit le vecteur half-precision en float32 (allocation).
// Utilisé quand l'interface demande explicitement []float32.
// Dans le hot path (searchSemantic, MMR), préférer VecRaw + CosineSimilarityHalf.
func (vs *VectorStore) VecFloat32(i int) []float32 {
	raw := vs.VecRaw(i)
	if raw == nil {
		return nil
	}
	out := make([]float32, vectorDim)
	for j := 0; j < vectorDim; j++ {
		hi := uint16(raw[j*2]) | uint16(raw[j*2+1])<<8
		out[j] = halfToFloat32(hi)
	}
	return out
}

// Set écrit un vecteur float32 en half-precision dans le mmap.
func (vs *VectorStore) Set(i int, vec []float32) {
	if i < 0 || i >= vs.count || len(vec) < vectorDim {
		return
	}
	offset := i * vectorDim * vectorBytesPerDim
	for j := 0; j < vectorDim; j++ {
		half := float32ToHalf(vec[j])
		vs.data[offset+j*2] = byte(half)
		vs.data[offset+j*2+1] = byte(half >> 8)
	}
}

// SetHalf écrit directement un vecteur half-precision (pas de conversion).
func (vs *VectorStore) SetHalf(i int, halfData []byte) {
	if i < 0 || i >= vs.count || len(halfData) < vectorDim*vectorBytesPerDim {
		return
	}
	offset := i * vectorDim * vectorBytesPerDim
	copy(vs.data[offset:], halfData[:vectorDim*vectorBytesPerDim])
}

// Count returns the number of vectors in the store.
func (vs *VectorStore) Count() int { return vs.count }

// Close unmaps the file and closes the handle.
// Le dé-mappage est délégué à la fonction platform-specific munmapData().
func (vs *VectorStore) Close() error {
	if vs.data != nil {
		if err := munmapData(vs.data); err != nil {
			vs.file.Close()
			return err
		}
		vs.data = nil
	}
	if vs.file != nil {
		return vs.file.Close()
	}
	return nil
}

// MMapData returns the raw byte slice of the mmap'd region (half-precision).
func (vs *VectorStore) MMapData() []byte { return vs.data }
