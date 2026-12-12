//go:build live

package msp

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"cobertura_msp/internal/oracle"
)

// Mide cuánto tarda dejar una página recién cargada, SIN enviar consultas, de las dos formas:
// ventana nueva (por defecto) y recarga de la misma ventana.
// Ejecutar: go test -tags live -run TestTiempoPaginaNueva -v ./internal/msp/
func TestTiempoPaginaNueva(t *testing.T) {
	b, err := StartBrowser()
	if err != nil {
		t.Skip(err)
	}
	defer b.Close()
	for _, recargar := range []bool{false, true} {
		g := NewGenerator(t.TempDir(), b)
		g.Recargar = recargar
		sl := &slot{}
		var total time.Duration
		const n = 4
		for i := 0; i < n+1; i++ {
			t0 := time.Now()
			if err := g.freshPage(sl); err != nil {
				t.Fatalf("recargar=%v carga %d: %v", recargar, i, err)
			}
			d := time.Since(t0)
			if i > 0 { // la primera siempre abre ventana
				total += d
			}
			t.Logf("recargar=%v carga %d: %v", recargar, i, d.Round(10*time.Millisecond))
			time.Sleep(2 * time.Second)
		}
		t.Logf("recargar=%v promedio: %v", recargar, (total / n).Round(10*time.Millisecond))
		sl.tab.close()
	}
}

// Dos consultas REALES seguidas, en el mismo puesto y con la misma fecha, de dos personas de
// un mismo trámite: cada PDF debe traer el nombre de su propia cédula. No imprime nombres ni
// cédulas. Conexión por variables de entorno (COB_ORA_HOST, COB_ORA_SERVICE, COB_ORA_USER,
// COB_ORA_PASS, COB_ORA_SCHEMA) y trámite en COB_TRAMITE (un trámite de menor con dependiente).
// Ejecutar: go test -tags live -run TestDosCedulasMismaFecha -v ./internal/msp/
func TestDosCedulasMismaFecha(t *testing.T) {
	host, pass := os.Getenv("COB_ORA_HOST"), os.Getenv("COB_ORA_PASS")
	if host == "" || pass == "" {
		t.Skip("faltan COB_ORA_HOST / COB_ORA_PASS")
	}
	schema := os.Getenv("COB_ORA_SCHEMA")
	db, err := oracle.Connect(oracle.ConnParams{Hosts: []string{host}, Service: os.Getenv("COB_ORA_SERVICE"), Schema: os.Getenv("COB_ORA_USER"), Pass: pass})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tramite int64
	fmt.Sscan(os.Getenv("COB_TRAMITE"), &tramite)
	if tramite == 0 {
		var n sql.NullInt64
		q := fmt.Sprintf(`SELECT MAX(DIG_TRAMITE) FROM %s.digitalizacion WHERE DIG_MENOR_EDAD = 'S'
			AND DIG_DEPENDIENTE_01 IS NOT NULL AND DIG_FECHA_HASTA IS NOT NULL AND DIG_HC IS NOT NULL
			AND DIG_PLANILLADO = 'S' AND FE_PLA_ANIOMES = :1`, schema)
		if err := db.QueryRow(q, os.Getenv("COB_PERIODO")).Scan(&n); err != nil || !n.Valid {
			t.Fatalf("no se encontró un trámite de prueba: %v", err)
		}
		tramite = n.Int64
	}
	tr, err := oracle.GetTramite(db, schema, tramite)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := oracle.GetNombresRef(db, tr)
	if err != nil {
		t.Fatal(err)
	}
	all := tr.BuildJobs()
	var jobs []Job
	for _, j := range all {
		if j.Tanda != 1 || len(jobs) == 2 {
			continue
		}
		spec := Job{Cedula: j.Cedula, Fecha: j.Fecha, PDFNum: j.PDFNum, Tramite: tramite}
		for ced, n := range refs {
			r := RefNombre{Cedula: ced, Paterno: n.Paterno, Materno: n.Materno, Primer: n.Primer, Segundo: n.Segundo, Libre: n.Libre}
			if ced == j.Cedula {
				spec.Ref = &r
			} else {
				spec.Otros = append(spec.Otros, r)
			}
		}
		jobs = append(jobs, spec)
	}
	if len(jobs) < 2 {
		t.Fatalf("el trámite %d no tiene dos personas que consultar", tramite)
	}
	t.Logf("trámite %d: %d consultas, misma fecha=%v, con referencia: %v y %v", tramite, len(jobs), jobs[0].Fecha == jobs[1].Fecha, jobs[0].Ref != nil, jobs[1].Ref != nil)

	b, err := StartBrowser()
	if err != nil {
		t.Skip(err)
	}
	defer b.Close()
	g := NewGenerator(t.TempDir(), b)
	g.MaxRetries = 2
	g.Validacion.MaxRechazos = 1 // sin reintentos: no gastar consultas
	t0 := time.Now()
	res := g.GenerateBatch(jobs, 1, nil) // un solo puesto: una consulta tras otra
	t.Logf("duración total: %v", time.Since(t0).Round(100*time.Millisecond))
	claves := map[string]bool{}
	for i, r := range res {
		if r.Error != nil {
			t.Errorf("CC_%02d: %v", r.PDFNum, r.Error)
			continue
		}
		pdf, err := os.ReadFile(r.PDFPath)
		if err != nil {
			t.Fatal(err)
		}
		texto, err := textoPDF(pdf)
		if err != nil {
			t.Fatal(err)
		}
		nombre := ExtraerNombre(texto)
		propio, _ := PuntajeNombre(jobs[i].Ref, nombre)
		otro := -1.0
		for k := range jobs[i].Otros {
			if p, ok := PuntajeNombre(&jobs[i].Otros[k], nombre); ok && p > otro {
				otro = p
			}
		}
		t.Logf("CC_%02d: validación=%s puntaje propio=%.2f mejor puntaje ajeno=%.2f palabras en el nombre=%d cédula impresa correcta=%v intentos=%d rechazos=%d",
			r.PDFNum, r.Validacion, propio, otro, len(normalizarNombre(nombre)), strings.Contains(texto, jobs[i].Cedula), r.Retries, r.Rechazos)
		if jobs[i].Ref != nil && propio < 0.80 {
			t.Errorf("CC_%02d: el nombre del PDF no corresponde a su cédula", r.PDFNum)
		}
		if c := claveNombre(nombre); c != "" {
			if claves[c] {
				t.Errorf("CC_%02d: mismo nombre que otro PDF del lote", r.PDFNum)
			}
			claves[c] = true
		}
	}
}
