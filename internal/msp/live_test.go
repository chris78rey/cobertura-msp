//go:build live

package msp

import "testing"

// Prueba contra el sitio real SIN enviar consultas: solo llena el formulario en varias
// ventanas a la vez y verifica que el calendario deja la fecha pedida.
// Ejecutar: go test -tags live -run TestFormularioParalelo -v ./internal/msp/
func TestFormularioParalelo(t *testing.T) {
	b, err := StartBrowser()
	if err != nil {
		t.Skip(err)
	}
	defer b.Close()
	g := NewGenerator(t.TempDir(), b)
	g.dryRun = true
	g.MaxRetries = 1
	fechas := []string{"01-10-2026", "17-09-2026", "01-07-2026", "15-11-2026", "05-12-2025", "01-10-2026"}
	var jobs []Job
	for i := 0; i < 18; i++ {
		jobs = append(jobs, Job{Cedula: "1712730132", Fecha: fechas[i%len(fechas)], PDFNum: i + 1})
	}
	for _, r := range g.GenerateBatch(jobs, 3, nil) {
		if r.Error != nil {
			t.Errorf("%s %s: %v", r.Cedula, r.Fecha, r.Error)
		}
	}
}
