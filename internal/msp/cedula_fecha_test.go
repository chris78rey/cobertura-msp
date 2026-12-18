package msp

import (
	"strings"
	"testing"
)

func TestComprobarCedulaFecha(t *testing.T) {
	es := strings.Replace(textoCertificado, "08 November 2026", "08 noviembre 2026", 1)
	casos := []struct {
		caso, texto, cedula, fecha string
		ok                         bool
	}{
		{"mes en inglés", textoCertificado, "1700000001", "08-11-2026", true},
		{"mes en español", es, "1700000001", "08-11-2026", true},
		{"cédula en la línea siguiente", strings.Replace(es, "Identificación: ", "Identificación:\n", 1), "1700000001", "08-11-2026", true},
		{"cédula de un beneficiario, no la del certificado", es, "1700000002", "08-11-2026", false},
		{"cédula incompleta", es, "170000000", "08-11-2026", false},
		{"otra fecha", es, "1700000001", "09-11-2026", false},
		{"fecha de consulta, no de cobertura", es, "1700000001", "01-12-2026", false},
		{"sin datos", "CONSULTA DE COBERTURA DE SALUD\n", "1700000001", "08-11-2026", false},
	}
	for _, c := range casos {
		if err := comprobarCedulaFecha(c.texto, Job{Cedula: c.cedula, Fecha: c.fecha}); (err == nil) != c.ok {
			t.Errorf("%s: err=%v", c.caso, err)
		}
	}
}
