package rag

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// ExportNPY writes all vectors from the index to a .npy file.
// Format: NumPy .npy v1.0, little-endian, C-order, float32.
// Shape: (n_vectors, dim) where dim is inferred from the first vector.
func (idx *Index) ExportNPY(path string) error {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	if len(idx.vectors) == 0 {
		return fmt.Errorf("no vectors to export")
	}

	dim := len(idx.vectors[0].Vector)
	if dim == 0 {
		return fmt.Errorf("zero-dimensional vector")
	}

	// Build header
	totalElements := len(idx.vectors) * dim
	headerStr := fmt.Sprintf("{'descr': '<f4', 'fortran_order': False, 'shape': (%d, %d), }", len(idx.vectors), dim)
	// Pad to 64-byte alignment (multiple of 16)
	paddedLen := 10 + len(headerStr)
	padding := ((paddedLen + 63) / 64 * 64) - paddedLen
	headerStr += strings.Repeat(" ", padding) + "\n"

	// Write .npy file
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	// Magic string + version
	magic := []byte{0x93, 'N', 'U', 'M', 'P', 'Y', 1, 0}
	if _, err := f.Write(magic); err != nil {
		return err
	}

	// Header length (uint16, little-endian)
	headerLen := make([]byte, 2)
	binary.LittleEndian.PutUint16(headerLen, uint16(len(headerStr)))
	if _, err := f.Write(headerLen); err != nil {
		return err
	}

	// Header
	if _, err := f.Write([]byte(headerStr)); err != nil {
		return err
	}

	// Data: flatten all vectors in C order
	buf := make([]byte, totalElements*4)
	for i, nv := range idx.vectors {
		for j, v := range nv.Vector {
			offset := (i*dim + j) * 4
			binary.LittleEndian.PutUint32(buf[offset:offset+4], math.Float32bits(v))
		}
	}
	if _, err := f.Write(buf); err != nil {
		return err
	}

	return nil
}

// ExportNPYWithLabels writes vectors + a sidecar labels CSV for identification.
// Labels file maps row index → note_id (title).
func (idx *Index) ExportNPYWithLabels(npyPath, labelsPath string) error {
	if err := idx.ExportNPY(npyPath); err != nil {
		return err
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	f, err := os.Create(labelsPath)
	if err != nil {
		return err
	}
	defer f.Close()

	// CSV header
	if _, err := fmt.Fprintln(f, "idx,note_id,title"); err != nil {
		return err
	}
	for i, nv := range idx.vectors {
		if _, err := fmt.Fprintf(f, "%d,%s,%s\n", i, nv.NoteID, nv.Title); err != nil {
			return err
		}
	}
	return nil
}

// NPYPath returns the canonical path for the NPY export.
func NPYPath(dataPath string) string {
	return filepath.Join(dataPath, ".vectors.npy")
}

// LabelsPath returns the canonical path for the labels CSV.
func LabelsPath(dataPath string) string {
	return filepath.Join(dataPath, ".vectors_labels.csv")
}
