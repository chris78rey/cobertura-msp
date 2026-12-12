package oracle

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/sijms/go-ora/v2"
)

type ConnParams struct {
	Hosts   []string
	Service string
	Schema  string
	Pass    string
}

type Tramite struct {
	DIG_TRAMITE        int64
	DIG_HC             sql.NullInt64 // historia clínica (solo la carga GetTramite)
	DIG_CEDULA         string
	DIG_DEPENDIENTE_01 string
	DIG_DEPENDIENTE_02 string
	DIG_MENOR_EDAD     string
	DIG_FECHA_PLANILLA string
	DIG_FECHA_HASTA    string
	DIG_FECHA_ALTA     string
	Tandas             int
}

type PDFJob struct {
	Cedula string
	Fecha  string
	PDFNum int
	Tanda  int
}

func Connect(p ConnParams) (*sql.DB, error) {
	host := p.Hosts[0]
	connStr := buildOracleDSN(p.Schema, p.Pass, host, p.Service)
	db, err := sql.Open("oracle", connStr)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	return db, db.Ping()
}

func GetTramite(db *sql.DB, schema string, digTramite int64) (*Tramite, error) {
	q := fmt.Sprintf(`SELECT DIG_TRAMITE, DIG_CEDULA, DIG_DEPENDIENTE_01, DIG_DEPENDIENTE_02,
		DIG_MENOR_EDAD, DIG_FECHA_PLANILLA, DIG_FECHA_HASTA, DIG_FECHA_ALTA, DIG_HC
		FROM %s.digitalizacion WHERE DIG_TRAMITE = :1`, schema)

	t := &Tramite{}
	var dep01, dep02 sql.NullString
	var planilla, hasta, alta sql.NullTime
	err := db.QueryRow(q, digTramite).Scan(
		&t.DIG_TRAMITE, &t.DIG_CEDULA, &dep01, &dep02,
		&t.DIG_MENOR_EDAD, &planilla, &hasta, &alta, &t.DIG_HC)
	if err != nil {
		return nil, fmt.Errorf("trámite %d no encontrado: %w", digTramite, err)
	}
	if dep01.Valid {
		t.DIG_DEPENDIENTE_01 = strings.TrimSpace(dep01.String)
	}
	if dep02.Valid {
		t.DIG_DEPENDIENTE_02 = strings.TrimSpace(dep02.String)
	}
	if planilla.Valid {
		t.DIG_FECHA_PLANILLA = planilla.Time.Format("02-01-2006")
	}
	if hasta.Valid {
		t.DIG_FECHA_HASTA = hasta.Time.Format("02-01-2006")
	}
	if alta.Valid {
		t.DIG_FECHA_ALTA = alta.Time.Format("02-01-2006")
	}
	t.Tandas = calcTandas(t)
	return t, nil
}

// parseFechaDMY interpreta "DD-MM-YYYY" (formato con el que se cargan las fechas del trámite).
func parseFechaDMY(s string) (time.Time, bool) {
	t, err := time.Parse("02-01-2006", strings.TrimSpace(s))
	return t, err == nil
}

// fechasConsulta aplica la regla de negocio de cobertura_integrada (_expandir_cedulas_para_cobertura):
//   - sin DIG_FECHA_HASTA no se consulta nada;
//   - por defecto se consulta una sola fecha: HASTA;
//   - si DIG_FECHA_PLANILLA < DIG_FECHA_ALTA se consultan dos: PLANILLA y ALTA (en lugar de HASTA).
func (t *Tramite) fechasConsulta() []string {
	if strings.TrimSpace(t.DIG_FECHA_HASTA) == "" {
		return nil
	}
	if pl, ok := parseFechaDMY(t.DIG_FECHA_PLANILLA); ok {
		if al, ok := parseFechaDMY(t.DIG_FECHA_ALTA); ok && pl.Before(al) {
			return []string{t.DIG_FECHA_PLANILLA, t.DIG_FECHA_ALTA}
		}
	}
	return []string{t.DIG_FECHA_HASTA}
}

// calcTandas = cantidad de fechas distintas que se consultan (0, 1 o 2).
func calcTandas(t *Tramite) int {
	return len(t.fechasConsulta())
}

// cedulasConsulta: el titular siempre; los dependientes solo si el titular es menor de edad
// (DIG_MENOR_EDAD = 'S'); el dependiente 2 se omite si es igual al 1.
func (t *Tramite) cedulasConsulta() []string {
	var cedulas []string
	if c := strings.TrimSpace(t.DIG_CEDULA); c != "" {
		cedulas = append(cedulas, c)
	}
	if strings.EqualFold(strings.TrimSpace(t.DIG_MENOR_EDAD), "S") {
		d1 := strings.TrimSpace(t.DIG_DEPENDIENTE_01)
		d2 := strings.TrimSpace(t.DIG_DEPENDIENTE_02)
		if d1 != "" {
			cedulas = append(cedulas, d1)
		}
		if d2 != "" && d2 != d1 {
			cedulas = append(cedulas, d2)
		}
	}
	return cedulas
}

// BuildJobs: por cada fecha de consulta, una consulta por cada cédula (CC_01, CC_02, ...).
func (t *Tramite) BuildJobs() []PDFJob {
	var jobs []PDFJob
	pdfNum := 1
	for i, fecha := range t.fechasConsulta() {
		for _, c := range t.cedulasConsulta() {
			jobs = append(jobs, PDFJob{Cedula: c, Fecha: fecha, PDFNum: pdfNum, Tanda: i + 1})
			pdfNum++
		}
	}
	return jobs
}

// GetGeneraciones retorna los DIG_ID_GENERACION distintos para un período
func GetGeneraciones(db *sql.DB, schema string, periodo string) ([]int64, error) {
	q := fmt.Sprintf(`SELECT DISTINCT DIG_ID_GENERACION FROM %s.digitalizacion 
		WHERE FE_PLA_ANIOMES = :1 AND DIG_PLANILLADO = 'S' AND DIG_ID_GENERACION IS NOT NULL 
		ORDER BY DIG_ID_GENERACION`, schema)
	rows, err := db.Query(q, periodo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []int64
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			continue
		}
		result = append(result, g)
	}
	return result, nil
}

// GetPeriodos retorna los FE_PLA_ANIOMES disponibles (últimos primero)
func GetPeriodos(db *sql.DB, schema string) ([]string, error) {
	rows, err := db.Query(fmt.Sprintf(`SELECT * FROM (
		SELECT FE_PLA_ANIOMES FROM %s.digitalizacion 
		WHERE FE_PLA_ANIOMES IS NOT NULL 
		GROUP BY FE_PLA_ANIOMES ORDER BY FE_PLA_ANIOMES DESC
	) WHERE ROWNUM <= 24`, schema))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			continue
		}
		result = append(result, p)
	}
	return result, nil
}

// GetPlanillasByGeneracion retorna los trámites para un período+generación con DIG_PLANILLADO='S'
func GetPlanillasByGeneracion(db *sql.DB, schema string, periodo string, generacion int64) ([]Tramite, error) {
	q := fmt.Sprintf(`SELECT DIG_TRAMITE, DIG_CEDULA, DIG_DEPENDIENTE_01, DIG_DEPENDIENTE_02,
		DIG_MENOR_EDAD, DIG_FECHA_PLANILLA, DIG_FECHA_HASTA, DIG_FECHA_ALTA
		FROM %s.digitalizacion 
		WHERE FE_PLA_ANIOMES = :1 AND DIG_ID_GENERACION = :2 AND DIG_PLANILLADO = 'S'
		ORDER BY DIG_TRAMITE`, schema)

	rows, err := db.Query(q, periodo, generacion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Tramite
	for rows.Next() {
		t := Tramite{}
		var dep01, dep02 sql.NullString
		var planilla, hasta, alta sql.NullTime
		if err := rows.Scan(&t.DIG_TRAMITE, &t.DIG_CEDULA, &dep01, &dep02,
			&t.DIG_MENOR_EDAD, &planilla, &hasta, &alta); err != nil {
			continue
		}
		if dep01.Valid {
			t.DIG_DEPENDIENTE_01 = strings.TrimSpace(dep01.String)
		}
		if dep02.Valid {
			t.DIG_DEPENDIENTE_02 = strings.TrimSpace(dep02.String)
		}
		if planilla.Valid {
			t.DIG_FECHA_PLANILLA = planilla.Time.Format("02-01-2006")
		}
		if hasta.Valid {
			t.DIG_FECHA_HASTA = hasta.Time.Format("02-01-2006")
		}
		if alta.Valid {
			t.DIG_FECHA_ALTA = alta.Time.Format("02-01-2006")
		}
		t.Tandas = calcTandas(&t)
		result = append(result, t)
	}
	return result, nil
}

// GetIdTramites retorna los DIG_ID_TRAMITE distintos para un período
func GetIdTramites(db *sql.DB, schema string, periodo string) ([]int64, error) {
	q := fmt.Sprintf(`SELECT DISTINCT DIG_ID_TRAMITE FROM %s.digitalizacion 
		WHERE FE_PLA_ANIOMES = :1 AND DIG_PLANILLADO = 'S' AND DIG_ID_TRAMITE IS NOT NULL 
		ORDER BY DIG_ID_TRAMITE`, schema)
	rows, err := db.Query(q, periodo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []int64
	for rows.Next() {
		var g int64
		if err := rows.Scan(&g); err != nil {
			continue
		}
		result = append(result, g)
	}
	return result, nil
}

// GetPlanillasByIdTramite retorna los trámites para un período+id_tramite con DIG_PLANILLADO='S'
func GetPlanillasByIdTramite(db *sql.DB, schema string, periodo string, idTramite int64) ([]Tramite, error) {
	q := fmt.Sprintf(`SELECT DIG_TRAMITE, DIG_CEDULA, DIG_DEPENDIENTE_01, DIG_DEPENDIENTE_02,
		DIG_MENOR_EDAD, DIG_FECHA_PLANILLA, DIG_FECHA_HASTA, DIG_FECHA_ALTA
		FROM %s.digitalizacion 
		WHERE FE_PLA_ANIOMES = :1 AND DIG_ID_TRAMITE = :2 AND DIG_PLANILLADO = 'S'
		ORDER BY DIG_TRAMITE`, schema)

	rows, err := db.Query(q, periodo, idTramite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []Tramite
	for rows.Next() {
		t := Tramite{}
		var dep01, dep02 sql.NullString
		var planilla, hasta, alta sql.NullTime
		if err := rows.Scan(&t.DIG_TRAMITE, &t.DIG_CEDULA, &dep01, &dep02,
			&t.DIG_MENOR_EDAD, &planilla, &hasta, &alta); err != nil {
			continue
		}
		if dep01.Valid {
			t.DIG_DEPENDIENTE_01 = strings.TrimSpace(dep01.String)
		}
		if dep02.Valid {
			t.DIG_DEPENDIENTE_02 = strings.TrimSpace(dep02.String)
		}
		if planilla.Valid {
			t.DIG_FECHA_PLANILLA = planilla.Time.Format("02-01-2006")
		}
		if hasta.Valid {
			t.DIG_FECHA_HASTA = hasta.Time.Format("02-01-2006")
		}
		if alta.Valid {
			t.DIG_FECHA_ALTA = alta.Time.Format("02-01-2006")
		}
		t.Tandas = calcTandas(&t)
		result = append(result, t)
	}
	return result, nil
}
