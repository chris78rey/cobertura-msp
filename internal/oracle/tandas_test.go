package oracle

import (
	"reflect"
	"testing"
)

// Reglas tomadas de cobertura_integrada/_expandir_cedulas_para_cobertura.
func TestBuildJobsReglasDeNegocio(t *testing.T) {
	type par struct{ c, f string }
	casos := []struct {
		nombre string
		tr     Tramite
		want   []par
	}{
		{"6164665: planilla=hasta=alta → 1 PDF",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N", DIG_FECHA_PLANILLA: "04-10-2026", DIG_FECHA_HASTA: "04-10-2026", DIG_FECHA_ALTA: "04-10-2026"},
			[]par{{"1", "04-10-2026"}}},
		{"sin alta → hasta",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N", DIG_FECHA_PLANILLA: "05-10-2026", DIG_FECHA_HASTA: "05-10-2026"},
			[]par{{"1", "05-10-2026"}}},
		{"planilla < alta → planilla y alta",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N", DIG_FECHA_PLANILLA: "02-10-2026", DIG_FECHA_HASTA: "03-10-2026", DIG_FECHA_ALTA: "03-10-2026"},
			[]par{{"1", "02-10-2026"}, {"1", "03-10-2026"}}},
		{"alta < planilla → hasta",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N", DIG_FECHA_PLANILLA: "05-10-2026", DIG_FECHA_HASTA: "06-10-2026", DIG_FECHA_ALTA: "03-10-2026"},
			[]par{{"1", "06-10-2026"}}},
		{"no menor ignora dependientes",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "3", DIG_FECHA_HASTA: "05-10-2026"},
			[]par{{"1", "05-10-2026"}}},
		{"menor: titular + 2 dependientes",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "S", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "3", DIG_FECHA_HASTA: "05-10-2026"},
			[]par{{"1", "05-10-2026"}, {"2", "05-10-2026"}, {"3", "05-10-2026"}}},
		{"menor: dep2 igual a dep1 se omite",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "S", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "2", DIG_FECHA_HASTA: "05-10-2026"},
			[]par{{"1", "05-10-2026"}, {"2", "05-10-2026"}}},
		{"menor con planilla < alta → 6 (por fecha, todas las cédulas)",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "S", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "3", DIG_FECHA_PLANILLA: "02-10-2026", DIG_FECHA_HASTA: "02-10-2026", DIG_FECHA_ALTA: "03-10-2026"},
			[]par{{"1", "02-10-2026"}, {"2", "02-10-2026"}, {"3", "02-10-2026"}, {"1", "03-10-2026"}, {"2", "03-10-2026"}, {"3", "03-10-2026"}}},
		{"sin fecha hasta → nada",
			Tramite{DIG_CEDULA: "1", DIG_MENOR_EDAD: "N"},
			nil},
	}
	for _, c := range casos {
		c.tr.Tandas = calcTandas(&c.tr)
		var got []par
		for i, j := range c.tr.BuildJobs() {
			got = append(got, par{j.Cedula, j.Fecha})
			if j.PDFNum != i+1 {
				t.Errorf("%s: PDFNum %d en posición %d", c.nombre, j.PDFNum, i)
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %v\n want %v", c.nombre, got, c.want)
		}
	}
}
