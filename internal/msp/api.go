package msp

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	MSP_BASE_URL       = "https://coberturasalud.msp.gob.ec/"
	ACTION_GET_CAPTCHA = "40e5613a02e25c0dfb759fd7f199149081432edf13"
	ACTION_API_CLIENT  = "70987a4dcfb783907102d476e4a450486019bbcc62"
)

// cryptoJSAESEncrypt emula CryptoJS.AES.encrypt(message, passphrase)
// Usa EVP_BytesToKey con MD5 para derivar key+IV, AES-256-CBC, PKCS7 padding.
// Output: base64("Salted__" + salt + ciphertext)
func cryptoJSAESEncrypt(plaintext, passphrase string) (string, error) {
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}

	key, iv := evpBytesToKey([]byte(passphrase), salt, 32, 16)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}

	padded := pkcs7Pad([]byte(plaintext), aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	mode := cipher.NewCBCEncrypter(block, iv)
	mode.CryptBlocks(ciphertext, padded)

	// OpenSSL/CryptoJS format: "Salted__" + salt + ciphertext
	buf := make([]byte, 8+8+len(ciphertext))
	copy(buf[0:8], []byte("Salted__"))
	copy(buf[8:16], salt)
	copy(buf[16:], ciphertext)

	return base64.StdEncoding.EncodeToString(buf), nil
}

// evpBytesToKey emula EVP_BytesToKey(password, salt, keyLen, ivLen) con 1 iteración MD5
func evpBytesToKey(password, salt []byte, keyLen, ivLen int) ([]byte, []byte) {
	totalLen := keyLen + ivLen
	derived := make([]byte, 0, totalLen)
	prev := []byte{}

	for len(derived) < totalLen {
		h := md5.New()
		h.Write(prev)
		h.Write(password)
		h.Write(salt)
		prev = h.Sum(nil)
		derived = append(derived, prev...)
	}

	return derived[:keyLen], derived[keyLen : keyLen+ivLen]
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - len(data)%blockSize
	pad := bytes.Repeat([]byte{byte(padLen)}, padLen)
	return append(data, pad...)
}

// csconsulta calcula el checksum sumando dígitos en pares consecutivos
func csconsultaCalc(cedula string) string {
	var out strings.Builder
	for i := 0; i < len(cedula); i += 2 {
		a := int(cedula[i] - '0')
		b := 0
		if i+1 < len(cedula) {
			b = int(cedula[i+1] - '0')
		}
		out.WriteString(fmt.Sprintf("%d", a+b))
	}
	return out.String()
}

// toPortalDate convierte YYYY-MM-DD → DD-MM-YYYY
func toPortalDate(fechaIso string) string {
	parts := strings.Split(fechaIso, "-")
	if len(parts) != 3 {
		return fechaIso
	}
	return parts[2] + "-" + parts[1] + "-" + parts[0]
}

// rscResponse parsea una respuesta RSC de Next.js (formato texto con líneas "1:...")
type rscResponse struct {
	Payload json.RawMessage
	Raw     string
	Cookie  string
}

// postAction hace un POST a la acción RSC del MSP
func postAction(actionID string, body interface{}, cookie string) (*rscResponse, error) {
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("json marshal: %w", err)
	}

	req, err := http.NewRequest("POST", MSP_BASE_URL, bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	req.Header.Set("Next-Action", actionID)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http post: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	text := string(bodyBytes)

	// Extraer cookie
	var newCookie string
	for _, c := range resp.Header["Set-Cookie"] {
		if idx := strings.Index(c, ";"); idx > 0 {
			newCookie = c[:idx]
			break
		}
	}
	if newCookie == "" {
		newCookie = cookie
	}

	// Parsear payload RSC (línea que empieza con "1:")
	payload, err := parseRSCPayload(text)
	if err != nil {
		return nil, err
	}

	return &rscResponse{
		Payload: payload,
		Raw:     text,
		Cookie:  newCookie,
	}, nil
}

// parseRSCPayload busca la línea "1:" en la respuesta RSC y parsea el JSON
func parseRSCPayload(text string) (json.RawMessage, error) {
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "1:") {
			return json.RawMessage(line[2:]), nil
		}
	}
	return nil, fmt.Errorf("respuesta RSC no reconocida: %s", text[:min(200, len(text))])
}

// QueryResult es el resultado de una consulta a la API del MSP
type QueryResult struct {
	Cedula string
	Fecha  string
	Data   json.RawMessage // JSON crudo de la respuesta
	Error  error
}

// QueryAPI consulta la API interna del MSP para una cédula y fecha
func QueryAPI(cedula, fecha string) (*QueryResult, error) {
	// Validar
	if len(cedula) != 10 {
		return nil, fmt.Errorf("cédula inválida: %s", cedula)
	}

	// Paso 1: obtener captcha/token
	reqID := randomUUID()
	captchaResp, err := postAction(ACTION_GET_CAPTCHA, []string{reqID}, "")
	if err != nil {
		return nil, fmt.Errorf("getCaptcha: %w", err)
	}

	var captchaData struct {
		Success string `json:"success"`
		Data    struct {
			Token string `json:"token"`
			ReqID string `json:"reqId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(captchaResp.Payload, &captchaData); err != nil {
		return nil, fmt.Errorf("parse captcha: %w", err)
	}
	if captchaData.Success != "success" {
		return nil, fmt.Errorf("captcha falló: %s", string(captchaResp.Payload)[:200])
	}
	token := captchaData.Data.Token

	// Paso 2: cifrar y consultar
	encCedula, err := cryptoJSAESEncrypt(cedula, token)
	if err != nil {
		return nil, fmt.Errorf("crypto cedula: %w", err)
	}
	encFecha, err := cryptoJSAESEncrypt(toPortalDate(fecha), token)
	if err != nil {
		return nil, fmt.Errorf("crypto fecha: %w", err)
	}

	queryBody := []interface{}{
		"cobertura",
		"POST",
		map[string]string{
			"identificacion": encCedula,
			"fechaConsulta":  encFecha,
			"token":          token,
			"csconsulta":     csconsultaCalc(cedula),
		},
	}

	resultResp, err := postAction(ACTION_API_CLIENT, queryBody, captchaResp.Cookie)
	if err != nil {
		return nil, fmt.Errorf("consulta: %w", err)
	}

	return &QueryResult{
		Cedula: cedula,
		Fecha:  fecha,
		Data:   resultResp.Payload,
	}, nil
}

// randomUUID genera un UUID v4 simple
func randomUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
