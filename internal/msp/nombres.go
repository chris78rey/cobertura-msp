package msp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Comparación de nombres: mismo método que el auditor de coberturas (sección 8 de su PLAN.md).
// Sirve para detectar un PDF armado con los datos de otra persona: la cédula impresa sale del
// formulario y siempre es la pedida, así que lo único que prueba a quién pertenece es el nombre.

// RefNombre es el nombre de referencia (Oracle) de una persona.
//   - De SIS.PACIENTES: Paterno/Materno/Primer/Segundo (se conoce la clase de cada palabra).
//   - De SIS.REFERENTES: Libre (un solo campo; el orden de apellidos y nombres no es fiable).
type RefNombre struct {
	Cedula  string
	Paterno string
	Materno string
	Primer  string
	Segundo string
	Libre   string
}

const (
	umbralPalabra         = 0.85
	levenshteinMaxPalabra = 1
	longitudMinLev        = 4
	similitudPorLev       = 0.95
	pesoApellidos         = 0.6
	pesoNombres           = 0.4
	penalizacionOpcional  = 0.03
	penalizacionSobrante  = 0.03
	penalizacionSobraMax  = 0.09
)

var particulas = map[string]bool{"DE": true, "DEL": true, "LA": true, "LAS": true, "LOS": true, "Y": true, "VDA": true}

var plegado = map[rune]rune{
	'Á': 'A', 'À': 'A', 'Â': 'A', 'Ä': 'A', 'Ã': 'A',
	'É': 'E', 'È': 'E', 'Ê': 'E', 'Ë': 'E',
	'Í': 'I', 'Ì': 'I', 'Î': 'I', 'Ï': 'I',
	'Ó': 'O', 'Ò': 'O', 'Ô': 'O', 'Ö': 'O', 'Õ': 'O',
	'Ú': 'U', 'Ù': 'U', 'Û': 'U', 'Ü': 'U',
	'Ñ': 'N', 'Ç': 'C',
}

// normalizarNombre: mayúsculas, sin tildes, Ñ→N, solo A–Z, sin partículas; devuelve las palabras.
func normalizarNombre(s string) []string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if p, ok := plegado[r]; ok {
			r = p
		}
		switch {
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case unicode.Is(unicode.Mn, r): // tilde como carácter combinante: se descarta
		default:
			b.WriteByte(' ')
		}
	}
	var out []string
	for _, w := range strings.Fields(b.String()) {
		if !particulas[w] {
			out = append(out, w)
		}
	}
	return out
}

// claveNombre: forma canónica (palabras normalizadas en orden alfabético) para saber si dos
// nombres son el mismo sin importar el orden.
func claveNombre(s string) string {
	w := normalizarNombre(s)
	sort.Strings(w)
	return strings.Join(w, " ")
}

func jaro(a, b string) float64 {
	if a == b {
		return 1
	}
	la, lb := len(a), len(b)
	if la == 0 || lb == 0 {
		return 0
	}
	rng := max(la, lb)/2 - 1
	if rng < 0 {
		rng = 0
	}
	ma, mb := make([]bool, la), make([]bool, lb)
	m := 0
	for i := 0; i < la; i++ {
		lo, hi := max(0, i-rng), min(lb, i+rng+1)
		for j := lo; j < hi; j++ {
			if !mb[j] && a[i] == b[j] {
				ma[i], mb[j] = true, true
				m++
				break
			}
		}
	}
	if m == 0 {
		return 0
	}
	t, k := 0, 0
	for i := 0; i < la; i++ {
		if !ma[i] {
			continue
		}
		for !mb[k] {
			k++
		}
		if a[i] != b[k] {
			t++
		}
		k++
	}
	fm := float64(m)
	return (fm/float64(la) + fm/float64(lb) + (fm-float64(t)/2)/fm) / 3
}

// jaroWinkler: prefijo máximo 4, factor 0,1 (el refuerzo solo se aplica por encima de 0,7).
func jaroWinkler(a, b string) float64 {
	s := jaro(a, b)
	if s <= 0.7 {
		return s
	}
	p := 0
	for p < 4 && p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	return s + 0.1*float64(p)*(1-s)
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+c))
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// similitudPalabra: Jaro-Winkler; una sola letra de diferencia en palabras de 4+ letras vale 0,95.
func similitudPalabra(a, b string) float64 {
	s := jaroWinkler(a, b)
	if min(len(a), len(b)) >= longitudMinLev && levenshtein(a, b) <= levenshteinMaxPalabra && s < similitudPorLev {
		s = similitudPorLev
	}
	return s
}

type claseP int

const (
	apellidoObligatorio claseP = iota
	apellidoOpcional
	nombreObligatorio
	nombreOpcional
	sinClase
)

type palabraRef struct {
	w string
	c claseP
}

func (r *RefNombre) palabras() []palabraRef {
	if r == nil {
		return nil
	}
	var out []palabraRef
	add := func(campo string, c claseP) {
		for _, w := range normalizarNombre(campo) {
			out = append(out, palabraRef{w, c})
		}
	}
	add(r.Paterno, apellidoObligatorio)
	add(r.Materno, apellidoOpcional)
	add(r.Primer, nombreObligatorio)
	add(r.Segundo, nombreOpcional)
	if len(out) == 0 {
		add(r.Libre, sinClase)
	}
	return out
}

// Vacia: no hay nombre de referencia utilizable.
func (r *RefNombre) Vacia() bool { return len(r.palabras()) == 0 }

// PuntajeNombre compara el nombre de referencia con el nombre leído del PDF y devuelve un
// puntaje entre 0 y 1. ok=false si falta alguno de los dos nombres.
func PuntajeNombre(ref *RefNombre, nombrePDF string) (puntaje float64, ok bool) {
	refs := ref.palabras()
	pdf := normalizarNombre(nombrePDF)
	if len(refs) == 0 || len(pdf) == 0 {
		return 0, false
	}

	// Emparejamiento: siempre la pareja de mayor similitud; por debajo del umbral no cuenta.
	type cand struct {
		s    float64
		i, j int
	}
	var cands []cand
	for i, r := range refs {
		for j, p := range pdf {
			if s := similitudPalabra(r.w, p); s >= umbralPalabra {
				cands = append(cands, cand{s, i, j})
			}
		}
	}
	sort.Slice(cands, func(x, y int) bool {
		a, b := cands[x], cands[y]
		if a.s != b.s {
			return a.s > b.s
		}
		if a.i != b.i {
			return a.i < b.i
		}
		return a.j < b.j
	})
	pareja := make([]float64, len(refs)) // similitud; -1 = sin pareja
	for i := range pareja {
		pareja[i] = -1
	}
	usada := make([]bool, len(pdf))
	for _, c := range cands {
		if pareja[c.i] < 0 && !usada[c.j] {
			pareja[c.i] = c.s
			usada[c.j] = true
		}
	}
	sobrantes := 0
	for _, u := range usada {
		if !u {
			sobrantes++
		}
	}

	pen := float64(sobrantes) * penalizacionSobrante
	if pen > penalizacionSobraMax {
		pen = penalizacionSobraMax
	}
	var sumA, sumN, sumT float64
	var nA, nN, nT int
	hayApellidos, apellidoConPareja := false, false
	for i, r := range refs {
		s := pareja[i]
		esApellido := r.c == apellidoObligatorio || r.c == apellidoOpcional
		esOpcional := r.c == apellidoOpcional || r.c == nombreOpcional
		if esApellido {
			hayApellidos = true
			if s >= 0 {
				apellidoConPareja = true
			}
		}
		if s < 0 {
			if esOpcional {
				pen += penalizacionOpcional // opcional sin pareja: no se evalúa
				continue
			}
			s = 0
		}
		switch {
		case r.c == sinClase:
			sumT, nT = sumT+s, nT+1
		case esApellido:
			sumA, nA = sumA+s, nA+1
		default:
			sumN, nN = sumN+s, nN+1
		}
	}

	var bruto float64
	switch {
	case refs[0].c == sinClase:
		if nT > 0 {
			bruto = sumT/float64(nT) - pen
		}
	case hayApellidos && !apellidoConPareja:
		bruto = 0
	case nA > 0 && nN > 0:
		bruto = pesoApellidos*sumA/float64(nA) + pesoNombres*sumN/float64(nN) - pen
	case nA > 0:
		bruto = sumA/float64(nA) - pen
	case nN > 0:
		bruto = sumN/float64(nN) - pen
	}
	if bruto < 0 {
		bruto = 0
	}
	if bruto > 1 {
		bruto = 1
	}
	return bruto, true
}

func sinTildesMayus(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if p, ok := plegado[r]; ok {
			r = p
		}
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

const (
	tituloCobertura = "CONSULTA DE COBERTURA DE SALUD"
	etiquetaCedula  = "DOCUMENTO DE IDENTIFICACI"
)

func esEtiqueta(lineaPlegada string) bool {
	return strings.Contains(lineaPlegada, etiquetaCedula) ||
		strings.Contains(lineaPlegada, "FECHA DE COBERTURA") ||
		strings.Contains(lineaPlegada, "FECHA DE CONSULTA") ||
		strings.Contains(lineaPlegada, tituloCobertura)
}

// ExtraerNombre devuelve el nombre impreso en el certificado a partir del texto del PDF
// (salida de pdftotext): las líneas entre el título "CONSULTA DE COBERTURA DE SALUD" y la
// línea "Número de documento de Identificación". Devuelve "" si el certificado no trae nombre.
func ExtraerNombre(texto string) string {
	if i := strings.IndexByte(texto, '\f'); i >= 0 {
		texto = texto[:i] // solo la primera página
	}
	var lineas []string
	for _, l := range strings.Split(texto, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lineas = append(lineas, l)
		}
	}
	titulo := -1
	for i, l := range lineas {
		if strings.Contains(sinTildesMayus(l), tituloCobertura) {
			titulo = i
			break
		}
	}
	if titulo < 0 {
		return ""
	}
	var nombre []string
	for i := titulo + 1; i < len(lineas); i++ {
		p := sinTildesMayus(lineas[i])
		if strings.Contains(p, etiquetaCedula) {
			return strings.Join(nombre, " ")
		}
		if esEtiqueta(p) {
			break
		}
		nombre = append(nombre, lineas[i])
	}
	// Sin línea de cédula: el nombre es la línea que sigue al título, salvo que sea otra etiqueta.
	if len(nombre) > 0 {
		return nombre[0]
	}
	return ""
}

// CheckPDFTools comprueba que pdftotext (Poppler) esté instalado: sin él no se puede validar
// a quién pertenece cada PDF.
func CheckPDFTools() error {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return fmt.Errorf("pdftotext no está instalado (paquete poppler-utils): %w", err)
	}
	return nil
}

// textoPDF extrae el texto del PDF con pdftotext (por stdin, sin escribir el PDF a disco).
func textoPDF(pdf []byte) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pdftotext: %w (%s)", err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// ErrServicioNoDisponible: el certificado trae «Servicio no disponible» en alguna institución.
var ErrServicioNoDisponible = errors.New("el portal respondió «Servicio no disponible» en alguna institución; no se guardó el PDF")

// servicioNoDisponible dice si el texto del certificado (salida de pdftotext) trae la frase
// «Servicio no disponible», sin importar mayúsculas ni cómo vengan partidos los espacios.
func servicioNoDisponible(texto string) bool {
	return strings.Contains(strings.Join(strings.Fields(strings.ToLower(texto)), " "), "servicio no disponible")
}

// Estados de la validación del nombre de un PDF aceptado.
const (
	ValCoincide       = "COINCIDE"
	ValRevisar        = "REVISAR"            // aceptado, pero el parecido es dudoso: revisar a mano
	ValSinReferencia  = "SIN_REFERENCIA"     // no hay nombre en Oracle con qué comparar
	ValSinNombrePDF   = "SIN_NOMBRE_PDF"     // el certificado no trae nombre
	ValNombreDistinto = "NOMBRE_NO_COINCIDE" // aceptado sin exigir el nombre (Job.SinNombre)
	ValForzado        = "FORZADO"            // habría sido rechazado; se aceptó por orden expresa
)

// Motivos de rechazo.
const (
	MotivoPuntajeBajo     = "PUNTAJE_BAJO"              // no se parece a la persona consultada
	MotivoOtraPersona     = "OTRA_PERSONA_DEL_TRAMITE"  // se parece más a otra persona del trámite
	MotivoIgualAlAnterior = "IGUAL_A_CONSULTA_ANTERIOR" // mismo nombre que el PDF anterior, cédula distinta
)

// ValidacionCfg son los parámetros de la validación de nombres.
type ValidacionCfg struct {
	Umbral        float64 // puntaje mínimo para aceptar (0,80)
	UmbralRevisar float64 // por debajo de este puntaje, el aceptado queda como REVISAR (0,92)
	MaxRechazos   int     // intentos antes de dar el trabajo por error (3)
}

func DefaultValidacion() ValidacionCfg {
	return ValidacionCfg{Umbral: 0.80, UmbralRevisar: 0.92, MaxRechazos: 3}
}

// veredicto es el resultado de validar el nombre de un PDF.
type veredicto struct {
	Estado  string  // si se acepta
	Motivo  string  // si se rechaza ("" = aceptado)
	Puntaje float64 // contra la persona consultada; -1 si no se pudo calcular
	Otro    float64 // mejor puntaje contra otra persona del trámite; -1 si no aplica
}

// validarNombre decide si el PDF (por su nombre impreso) corresponde a la persona del job.
// prevClave/prevCedula: nombre (claveNombre) y cédula del último PDF aceptado en la misma pestaña.
func validarNombre(nombrePDF string, j Job, prevClave, prevCedula string, cfg ValidacionCfg) veredicto {
	v := veredicto{Puntaje: -1, Otro: -1}
	clave := claveNombre(nombrePDF)
	if clave == "" {
		v.Estado = ValSinNombrePDF
		return v
	}
	if p, ok := PuntajeNombre(j.Ref, nombrePDF); ok {
		v.Puntaje = p
	}
	for i := range j.Otros {
		o := &j.Otros[i]
		if o.Cedula == j.Cedula {
			continue
		}
		if p, ok := PuntajeNombre(o, nombrePDF); ok && p > v.Otro {
			v.Otro = p
		}
	}

	// 1) El síntoma exacto del defecto: mismo nombre que el PDF anterior con otra cédula.
	if prevClave != "" && clave == prevClave && prevCedula != j.Cedula {
		v.Motivo = MotivoIgualAlAnterior
		return v
	}
	// 2) Se parece más a otra persona del trámite que a la consultada. Si la consultada no
	//    tiene referencia, basta con que coincida (>= umbral) con otra.
	//    (Si ninguno de los dos parecidos llega al umbral, es simplemente un puntaje bajo.)
	if v.Otro > v.Puntaje && (v.Otro >= cfg.Umbral || v.Puntaje >= cfg.Umbral) {
		v.Motivo = MotivoOtraPersona
		return v
	}
	// 3) Umbral contra la persona consultada.
	switch {
	case v.Puntaje < 0:
		v.Estado = ValSinReferencia
	case v.Puntaje < cfg.Umbral:
		v.Motivo = MotivoPuntajeBajo
	case v.Puntaje < cfg.UmbralRevisar:
		v.Estado = ValRevisar
	default:
		v.Estado = ValCoincide
	}
	return v
}

// NombreError: el PDF se rechazó por su nombre en todos los intentos permitidos.
type NombreError struct {
	Motivo      string  // motivo del último rechazo
	Puntaje     float64 // puntaje del último rechazo (-1 si no hubo referencia)
	Intentos    int
	MismoNombre bool // todos los intentos trajeron el mismo nombre
}

func (e *NombreError) Error() string {
	det := "los intentos trajeron nombres distintos: probable mezcla de datos en el portal"
	if e.MismoNombre {
		det = "todos los intentos trajeron el mismo nombre: revisar el nombre registrado en Oracle"
		if e.Motivo != MotivoPuntajeBajo {
			det = "todos los intentos trajeron el mismo nombre: revisar a mano"
		}
	}
	p := "sin puntaje"
	if e.Puntaje >= 0 {
		p = fmt.Sprintf("puntaje %.2f", e.Puntaje)
	}
	return fmt.Sprintf("el nombre del PDF no corresponde a la persona consultada (%s, %s, %d intentos; %s)", e.Motivo, p, e.Intentos, det)
}
