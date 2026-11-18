package oracle

import "testing"

func TestBuildJobsNoDuplicaMismaFecha(t *testing.T) {
	casos := []struct {
		nombre string
		tr     Tramite
		want   int
	}{
		{"sin alta", Tramite{DIG_CEDULA: "1", DIG_FECHA_HASTA: "04-10-2026"}, 1},
		{"alta igual a hasta (6164665)", Tramite{DIG_CEDULA: "1", DIG_FECHA_PLANILLA: "04-10-2026", DIG_FECHA_HASTA: "04-10-2026", DIG_FECHA_ALTA: "04-10-2026"}, 1},
		{"alta distinta", Tramite{DIG_CEDULA: "1", DIG_FECHA_HASTA: "04-10-2026", DIG_FECHA_ALTA: "15-10-2026"}, 2},
		{"alta distinta con 2 dependientes", Tramite{DIG_CEDULA: "1", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "3", DIG_FECHA_HASTA: "04-10-2026", DIG_FECHA_ALTA: "15-10-2026"}, 6},
		{"alta igual con 2 dependientes", Tramite{DIG_CEDULA: "1", DIG_DEPENDIENTE_01: "2", DIG_DEPENDIENTE_02: "3", DIG_FECHA_HASTA: "04-10-2026", DIG_FECHA_ALTA: "04-10-2026"}, 3},
	}
	for _, c := range casos {
		c.tr.Tandas = calcTandas(&c.tr)
		jobs := c.tr.BuildJobs()
		if len(jobs) != c.want {
			t.Errorf("%s: %d jobs, esperaba %d", c.nombre, len(jobs), c.want)
		}
		seen := map[string]bool{}
		for _, j := range jobs {
			k := j.Cedula + "|" + j.Fecha
			if seen[k] {
				t.Errorf("%s: consulta duplicada %s", c.nombre, k)
			}
			seen[k] = true
		}
	}
}
