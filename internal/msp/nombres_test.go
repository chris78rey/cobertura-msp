package msp

import (
	"os/exec"
	"testing"
)

// Todos los nombres y cédulas de estas pruebas son ficticios.

func pac(pat, mat, pri, seg string) *RefNombre {
	return &RefNombre{Paterno: pat, Materno: mat, Primer: pri, Segundo: seg}
}

// Ejemplos que DEBEN cumplirse (PLAN.md del auditor, sección 8.8).
func TestPuntajeNombreEjemplosDelPlan(t *testing.T) {
	const coincide, revisar = 0.92, 0.80
	casos := []struct {
		caso string
		ref  *RefNombre
		pdf  string
		ok   func(p float64) bool
	}{
		{"idéntico", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "PEREZ GOMEZ JUAN CARLOS", func(p float64) bool { return p == 1 }},
		{"orden invertido", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "JUAN CARLOS PEREZ GOMEZ", func(p float64) bool { return p >= coincide }},
		{"tildes y segundo nombre nulo en la referencia", pac("PÉREZ", "GÓMEZ", "JUAN", ""), "PEREZ GOMEZ JUAN CARLOS", func(p float64) bool { return p >= coincide }},
		{"segundo nombre ausente en el PDF", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "PEREZ GOMEZ JUAN", func(p float64) bool { return p >= coincide }},
		{"Ñ y una letra distinta", pac("GONZALES", "MUÑOZ", "MARIA", "JOSE"), "GONZALEZ MUNOZ MARIA JOSE", func(p float64) bool { return p >= coincide }},
		{"partículas", pac("DE LA TORRE", "RUIZ", "ANA", "LUCIA"), "TORRE RUIZ ANA LUCIA", func(p float64) bool { return p >= coincide }},
		{"mismos apellidos, otros nombres", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "PEREZ GOMEZ MARIA ELENA", func(p float64) bool { return p < coincide }},
		{"ningún apellido", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "LOPEZ SALAZAR JUAN CARLOS", func(p float64) bool { return p < revisar }},
		{"otra persona", pac("PEREZ", "GOMEZ", "JUAN", "CARLOS"), "ZAMBRANO VERA LUISA", func(p float64) bool { return p < revisar }},
	}
	for _, c := range casos {
		p, ok := PuntajeNombre(c.ref, c.pdf)
		if !ok || !c.ok(p) {
			t.Errorf("%s: puntaje %.3f (ok=%v) no cumple", c.caso, p, ok)
		}
	}
}

func TestPuntajeNombreReferentes(t *testing.T) {
	// SIS.REFERENTES: un solo campo, nombres primero o apellidos primero.
	ref := &RefNombre{Libre: "Juan Carlos Pérez Gómez"}
	if p, ok := PuntajeNombre(ref, "PEREZ GOMEZ JUAN CARLOS"); !ok || p != 1 {
		t.Errorf("referente en otro orden: %.3f", p)
	}
	if p, _ := PuntajeNombre(ref, "ZAMBRANO VERA LUISA MARIA"); p >= 0.80 {
		t.Errorf("referente distinto: %.3f", p)
	}
	// Referente con solo dos palabras frente al nombre completo del PDF.
	if p, _ := PuntajeNombre(&RefNombre{Libre: "JUAN PEREZ"}, "PEREZ GOMEZ JUAN CARLOS"); p < 0.92 {
		t.Errorf("referente corto: %.3f", p)
	}
}

func TestPuntajeNombreSinDatos(t *testing.T) {
	if _, ok := PuntajeNombre(nil, "PEREZ GOMEZ JUAN"); ok {
		t.Error("sin referencia debe dar ok=false")
	}
	if _, ok := PuntajeNombre(&RefNombre{}, "PEREZ GOMEZ JUAN"); ok {
		t.Error("referencia vacía debe dar ok=false")
	}
	if _, ok := PuntajeNombre(pac("PEREZ", "GOMEZ", "JUAN", ""), "  "); ok {
		t.Error("PDF sin nombre debe dar ok=false")
	}
}

func TestSimilitudPalabra(t *testing.T) {
	if s := jaroWinkler("MARTHA", "MARHTA"); s < 0.961 || s > 0.962 {
		t.Errorf("jaroWinkler(MARTHA, MARHTA) = %.4f, esperaba 0.9611", s)
	}
	if s := jaroWinkler("DIXON", "DICKSONX"); s < 0.813 || s > 0.814 {
		t.Errorf("jaroWinkler(DIXON, DICKSONX) = %.4f, esperaba 0.8133", s)
	}
	if levenshtein("GONZALES", "GONZALEZ") != 1 || levenshtein("", "ABC") != 3 || levenshtein("KITTEN", "SITTING") != 3 {
		t.Error("levenshtein")
	}
	if similitudPalabra("ANA", "ANO") >= 0.95 { // menos de 4 letras: no aplica la regla de una letra
		t.Error("regla de Levenshtein aplicada a palabra corta")
	}
}

const textoCertificado = `RED PÚBLICA INTEGRAL DE SALUD

CONSULTA DE COBERTURA DE SALUD
PEREZ GOMEZ JUAN CARLOS
Número de documento de Identificación: 1700000001
IESS, ISSFA, ISSPOL
Seguro
IESS

Fecha de Cobertura de Seguro de Salud: 08 November 2026

RED PRIVADA COMPLEMENTARIA
Identificación del Beneficiario
1700000002
LOPEZ SALAZAR MARIA

Fecha de consulta: 2026-12-01 04:11
1/1
` + "\f" + `RED PRIVADA COMPLEMENTARIA (CONTINUACIÓN)
OTRO TEXTO
`

func TestExtraerNombre(t *testing.T) {
	if n := ExtraerNombre(textoCertificado); n != "PEREZ GOMEZ JUAN CARLOS" {
		t.Errorf("nombre = %q", n)
	}
	// Nombre partido en dos líneas.
	if n := ExtraerNombre("CONSULTA DE COBERTURA DE SALUD\nDE LA TORRE RUIZ\nANA LUCIA\nNúmero de documento de Identificación:\n1700000003\n"); n != "DE LA TORRE RUIZ ANA LUCIA" {
		t.Errorf("nombre en dos líneas = %q", n)
	}
	// Certificado sin nombre: la cédula sigue directamente al título.
	if n := ExtraerNombre("RED PÚBLICA INTEGRAL DE SALUD\nCONSULTA DE COBERTURA DE SALUD\nNúmero de documento de Identificación: 1700000001\nIESS\n"); n != "" {
		t.Errorf("sin nombre = %q", n)
	}
	// Sin título no hay nombre.
	if n := ExtraerNombre("PEREZ GOMEZ JUAN\nNúmero de documento de Identificación: 1700000001\n"); n != "" {
		t.Errorf("sin título = %q", n)
	}
	// Sin línea de cédula: la línea que sigue al título, salvo que sea una etiqueta.
	if n := ExtraerNombre("CONSULTA DE COBERTURA DE SALUD\nPEREZ GOMEZ JUAN\nIESS\n"); n != "PEREZ GOMEZ JUAN" {
		t.Errorf("sin línea de cédula = %q", n)
	}
	if n := ExtraerNombre("CONSULTA DE COBERTURA DE SALUD\nFecha de Cobertura de Seguro de Salud: 08 November 2026\n"); n != "" {
		t.Errorf("etiqueta tras el título = %q", n)
	}
}

func TestValidarNombre(t *testing.T) {
	cfg := DefaultValidacion()
	hijo := RefNombre{Cedula: "1700000001", Paterno: "PEREZ", Materno: "GOMEZ", Primer: "JUAN", Segundo: "CARLOS"}
	padre := RefNombre{Cedula: "1700000002", Paterno: "PEREZ", Materno: "LOPEZ", Primer: "PEDRO", Segundo: "JOSE"}
	madre := RefNombre{Cedula: "1700000003", Libre: "ANA LUCIA GOMEZ RUIZ"} // de SIS.REFERENTES
	jobDe := func(yo RefNombre, otros ...RefNombre) Job {
		return Job{Cedula: yo.Cedula, Ref: &yo, Otros: otros, Tramite: 1, PDFNum: 1}
	}
	casos := []struct {
		caso       string
		pdf        string
		job        Job
		prevNombre string
		prevCedula string
		estado     string
		motivo     string
	}{
		{"coincide", "PEREZ GOMEZ JUAN CARLOS", jobDe(hijo, padre, madre), "", "", ValCoincide, ""},
		{"coincide con referencia de REFERENTES", "GOMEZ RUIZ ANA LUCIA", jobDe(madre, hijo, padre), "", "", ValCoincide, ""},
		{"no coincide", "ZAMBRANO VERA LUISA", jobDe(hijo, padre, madre), "", "", "", MotivoPuntajeBajo},
		{"PDF del padre en la consulta del hijo", "PEREZ LOPEZ PEDRO JOSE", jobDe(hijo, padre, madre), "", "", "", MotivoOtraPersona},
		{"PDF de la madre en la consulta del padre", "GOMEZ RUIZ ANA LUCIA", jobDe(padre, hijo, madre), "", "", "", MotivoOtraPersona},
		{"mismo nombre que la consulta anterior, otra cédula", "PEREZ GOMEZ JUAN CARLOS", jobDe(padre, hijo, madre), "JUAN CARLOS PÉREZ GÓMEZ", hijo.Cedula, "", MotivoIgualAlAnterior},
		{"mismo nombre que la anterior, misma cédula (segunda fecha)", "PEREZ GOMEZ JUAN CARLOS", jobDe(hijo, padre, madre), "PEREZ GOMEZ JUAN CARLOS", hijo.Cedula, ValCoincide, ""},
		{"igual al anterior aunque no haya referencias", "PEREZ GOMEZ JUAN CARLOS", Job{Cedula: "1700000009"}, "PEREZ GOMEZ JUAN CARLOS", "1700000001", "", MotivoIgualAlAnterior},
		{"sin referencia", "PEREZ GOMEZ JUAN CARLOS", Job{Cedula: "1700000009"}, "", "", ValSinReferencia, ""},
		{"sin referencia propia pero es otra persona del trámite", "PEREZ GOMEZ JUAN CARLOS", Job{Cedula: "1700000009", Otros: []RefNombre{hijo}}, "", "", "", MotivoOtraPersona},
		{"sin referencia propia y no se parece a nadie", "ZAMBRANO VERA LUISA", Job{Cedula: "1700000009", Otros: []RefNombre{hijo}}, "", "", ValSinReferencia, ""},
		{"PDF sin nombre", "", jobDe(hijo, padre), "PEREZ GOMEZ JUAN CARLOS", "1700000002", ValSinNombrePDF, ""},
		{"parecido dudoso queda en revisar", "PEREZ GOMEZ JUAN ANDRES MATEO LUIS", Job{Cedula: "1", Ref: pac("PEREZ", "GOMEZ", "JUAN", "")}, "", "", ValRevisar, ""},
		{"hermano: mismos apellidos y primer nombre, se parece más al otro", "PEREZ GOMEZ JUAN PABLO", jobDe(hijo, RefNombre{Cedula: "1700000004", Paterno: "PEREZ", Materno: "GOMEZ", Primer: "JUAN", Segundo: "PABLO"}), "", "", "", MotivoOtraPersona},
	}
	for _, c := range casos {
		v := validarNombre(c.pdf, c.job, claveNombre(c.prevNombre), c.prevCedula, cfg)
		if v.Estado != c.estado || v.Motivo != c.motivo {
			t.Errorf("%s: estado=%q motivo=%q (puntaje %.2f, otro %.2f); esperaba estado=%q motivo=%q",
				c.caso, v.Estado, v.Motivo, v.Puntaje, v.Otro, c.estado, c.motivo)
		}
	}

	// El umbral es configurable.
	estricto := ValidacionCfg{Umbral: 0.99, UmbralRevisar: 0.99, MaxRechazos: 3}
	if v := validarNombre("PEREZ GOMEZ JUAN", jobDe(hijo), "", "", estricto); v.Motivo != MotivoPuntajeBajo {
		t.Errorf("umbral 0.99: %+v", v)
	}
}

func TestNombreErrorNoRevelaDatos(t *testing.T) {
	e := &NombreError{Motivo: MotivoPuntajeBajo, Puntaje: 0.41, Intentos: 3, MismoNombre: true}
	if msg := e.Error(); msg == "" || !todasIguales([]string{"A", "A"}) || todasIguales([]string{"A", "B"}) {
		t.Error(msg)
	}
}

func TestTextoPDFIlegibleEsError(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext no instalado")
	}
	if _, err := textoPDF([]byte("esto no es un PDF")); err == nil {
		t.Error("un PDF ilegible debe dar error, no un texto vacío")
	}
}

func TestServicioNoDisponible(t *testing.T) {
	malos := []string{
		"IESS\nServicio no disponible\nServicio no disponible",
		"ISSFA   SERVICIO   NO\nDISPONIBLE",
		"servicio\tno disponible",
	}
	for _, s := range malos {
		if !servicioNoDisponible(s) {
			t.Errorf("no detectó «Servicio no disponible» en %q", s)
		}
	}
	buenos := []string{
		"",
		"CONSULTA DE COBERTURA DE SALUD\nPERSONA DE PRUEBA\nIESS\nSin cobertura",
		"El servicio está disponible",
	}
	for _, s := range buenos {
		if servicioNoDisponible(s) {
			t.Errorf("marcó como «Servicio no disponible» un texto que no lo dice: %q", s)
		}
	}
}
