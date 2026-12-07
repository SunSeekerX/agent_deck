package formats

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/i18n"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// Format 表示配置文件底层格式类型
type Format string

const (
	FormatJSON     Format = "json"
	FormatJSONC    Format = "jsonc"
	FormatTOML     Format = "toml"
	FormatYAML     Format = "yaml"
	FormatEnv      Format = "env"
	FormatMarkdown Format = "markdown"
	FormatSQLite   Format = "sqlite"
	FormatText     Format = "text"
)

// Detect 根据文件名和扩展名推断配置格式
func Detect(path string) Format {
	base := strings.ToLower(filepath.Base(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return FormatEnv
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".json":
		return FormatJSON
	case ".jsonc":
		return FormatJSONC
	case ".toml":
		return FormatTOML
	case ".yaml", ".yml":
		return FormatYAML
	case ".env":
		return FormatEnv
	case ".md", ".markdown":
		return FormatMarkdown
	case ".db", ".sqlite", ".sqlite3", ".vscdb":
		return FormatSQLite
	default:
		return FormatText
	}
}

// DisplayName 返回中文展示名
func (f Format) DisplayName() string {
	switch f {
	case FormatJSON:
		return "JSON"
	case FormatJSONC:
		return "JSONC"
	case FormatTOML:
		return "TOML"
	case FormatYAML:
		return "YAML"
	case FormatEnv:
		return ".env"
	case FormatMarkdown:
		return "Markdown"
	case FormatSQLite:
		return "SQLite"
	default:
		return i18n.T("t_err_formats_type_text")
	}
}

// Validate 写入前对配置文本进行严格语法校验
func Validate(format Format, content string) error {
	trimmed := strings.TrimSpace(content)
	switch format {
	case FormatJSON:
		if trimmed == "" {
			return i18n.NewError("t_err_formats_json_empty", "JSON content cannot be empty", nil, nil)
		}
		raw := []byte(content)
		if !json.Valid(raw) {
			var v any
			err := json.Unmarshal(raw, &v)
			return i18n.NewError("t_err_formats_json_syntax", "JSON syntax error", nil, err)
		}
		return nil
	case FormatJSONC:
		if trimmed == "" {
			return i18n.NewError("t_err_formats_jsonc_empty", "JSONC content cannot be empty", nil, nil)
		}
		cleaned := []byte(StripJSONCComments(content))
		if !json.Valid(cleaned) {
			var v any
			err := json.Unmarshal(cleaned, &v)
			return i18n.NewError("t_err_formats_jsonc_syntax", "JSONC syntax error", nil, err)
		}
		return nil
	case FormatTOML:
		if trimmed == "" {
			return nil
		}
		var v map[string]any
		if _, err := toml.Decode(content, &v); err != nil {
			return i18n.NewError("t_err_formats_toml_syntax", "TOML syntax error", nil, err)
		}
		return nil
	case FormatYAML:
		if trimmed == "" {
			return nil
		}
		var node yaml.Node
		if err := yaml.Unmarshal([]byte(content), &node); err != nil {
			return i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
		}
		return nil
	case FormatEnv:
		return ValidateEnv(content)
	default:
		return nil
	}
}

// PrettyFormat 对支持的格式进行美化排版（JSONC 仅当无注释时美化，防止误删注释）
func PrettyFormat(format Format, content string) (string, error) {
	if err := Validate(format, content); err != nil {
		return "", err
	}
	switch format {
	case FormatJSON:
		var v any
		if err := json.Unmarshal([]byte(content), &v); err != nil {
			return "", err
		}
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return "", err
		}
		return string(b) + "\n", nil
	case FormatYAML:
		var node yaml.Node
		if err := yaml.Unmarshal([]byte(content), &node); err != nil {
			return "", err
		}
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(&node); err != nil {
			return "", err
		}
		_ = enc.Close()
		return buf.String(), nil
	default:
		return content, nil
	}
}
