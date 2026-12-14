package stream

import (
	"bytes"
	_ "embed"
	"html/template"
	"strings"
	"unicode/utf8"
)

//go:embed login.html
var loginSource string

var loginPage = template.Must(template.New("login").Parse(loginSource))

type LoginPage struct {
	Name     string
	Product  string
	Title    string
	Message  string
	Failed   bool
	Template string
}

func (p LoginPage) GetMark() string {
	r, size := utf8.DecodeRuneInString(p.Product)
	if size == 0 {
		return ""
	}
	return strings.ToUpper(string(r))
}

func GetLoginPage(page LoginPage) ([]byte, error) {
	var out bytes.Buffer
	var own error
	if page.Template != "" {
		custom, err := template.New("login").Parse(page.Template)
		if err == nil {
			err = custom.Execute(&out, page)
		}
		if err == nil {
			return out.Bytes(), nil
		}
		own = err
		out.Reset()
	}
	if err := loginPage.Execute(&out, page); err != nil {
		return out.Bytes(), err
	}
	return out.Bytes(), own
}
