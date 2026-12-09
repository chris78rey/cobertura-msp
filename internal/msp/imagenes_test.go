package msp

import (
	"os"
	"testing"
)

func TestCountPDFImages(t *testing.T) {
	casos := map[string]int{
		"../../archivos/BAJADA_SIITO.pdf": 3,
		"../../archivos/CC_01.pdf":        0,
		"../../archivos/CC_02.pdf":        1,
	}
	for path, want := range casos {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Skipf("muestra no disponible: %v", err)
		}
		if got := countPDFImages(data); got != want {
			t.Errorf("%s: %d imágenes, se esperaban %d", path, got, want)
		}
	}
	if got := countPDFImages([]byte("<< /Type /XObject /Subtype /Image >> << /Subtype/Image >> /Subtype /ImageMask")); got != 2 {
		t.Errorf("conteo sintético = %d, se esperaban 2", got)
	}
}
