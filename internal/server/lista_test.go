package server

import (
	"archive/zip"
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSinRepetidos(t *testing.T) {
	if got := sinRepetidos([]int64{3, 1, 3, 2, 1}); !reflect.DeepEqual(got, []int64{3, 1, 2}) {
		t.Errorf("got %v", got)
	}
}

func TestQueryListaVaciaORepleta(t *testing.T) {
	s := New(nil, "x", t.TempDir())
	for _, body := range []string{`{"tramites":[]}`, `no es json`} {
		w := httptest.NewRecorder()
		s.handleQueryLista(w, httptest.NewRequest("POST", "/api/query-lista", strings.NewReader(body)))
		if w.Code != 400 {
			t.Errorf("%s: código %d", body, w.Code)
		}
	}
}

// El ZIP de un cliente trae solo sus planillas aunque otro haya generado después.
func TestZipPorCliente(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"1", "2"} {
		os.MkdirAll(filepath.Join(dir, n), 0755)
		os.WriteFile(filepath.Join(dir, n, "CC_01.pdf"), []byte("x"), 0644)
	}
	s := New(nil, "x", dir)
	s.lastPorClient["a"], s.lastPorClient["b"], s.lastTramites = []int64{1}, []int64{2}, []int64{2}

	w := httptest.NewRecorder()
	s.handleDownloadZip(w, httptest.NewRequest("GET", "/api/download-zip?client=a", nil))
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 1 || z.File[0].Name != "1/CC_01.pdf" {
		t.Errorf("contenido inesperado: %d archivos", len(z.File))
	}
	w = httptest.NewRecorder()
	s.handleDownloadZip(w, httptest.NewRequest("GET", "/api/download-zip?client=desconocido", nil))
	if w.Code != 404 {
		t.Errorf("cliente sin generación: código %d", w.Code)
	}
}
