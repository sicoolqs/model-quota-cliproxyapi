package config

import (
	"testing"

	"model-quota-cliproxyapi/internal/secretbox"
)

func TestParseEmpty(t *testing.T) {
	parsed, errParse := Parse(nil)
	if errParse != nil {
		t.Fatalf("空配置不应报错: %v", errParse)
	}
	if parsed.GLMEndpoint() == "" || parsed.DeepSeekEndpoint() == "" {
		t.Fatal("端点不应为空")
	}
	if parsed.Timeout() != DefaultTimeoutSeconds {
		t.Errorf("默认超时应为 %d，得到 %d", DefaultTimeoutSeconds, parsed.Timeout())
	}
}

func TestParseFields(t *testing.T) {
	parsed, errParse := Parse([]byte(
		"glm_api_key: key-1\nglm_region: intl\ndeepseek_api_key: key-2\ntimeout_seconds: 30\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if parsed.GLMAPIKey != "key-1" || parsed.DeepSeekAPIKey != "key-2" {
		t.Errorf("key 解析不符: %+v", parsed)
	}
	if parsed.OpenCodeEndpoint() != "https://opencode.ai/zen/go/v1/usage" {
		t.Errorf("OpenCode 端点不符: %s", parsed.OpenCodeEndpoint())
	}
	if parsed.OpenCodeZenEndpoint() != "https://opencode.ai/console/api/billing/status" {
		t.Errorf("OpenCode Zen 端点不符: %s", parsed.OpenCodeZenEndpoint())
	}
	if parsed.TraeEndpoint() != DefaultTraeBaseURL {
		t.Errorf("Trae 默认端点不符: %s", parsed.TraeEndpoint())
	}
	if parsed.GLMEndpoint() != "https://api.z.ai/api/monitor/usage/quota/limit" {
		t.Errorf("国际版端点不符: %s", parsed.GLMEndpoint())
	}
	if parsed.Timeout() != 30 {
		t.Errorf("超时应为 30，得到 %d", parsed.Timeout())
	}
}

func TestParseTraeFields(t *testing.T) {
	parsed, errParse := Parse([]byte(
		"trae_console_email: user@example.com\ntrae_console_password: secret\ntrae_base_url: \"https://trae.example.com/\"\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if parsed.TraeConsoleEmail != "user@example.com" || parsed.TraeConsolePassword != "secret" {
		t.Errorf("Trae 凭据解析不符: %+v", parsed)
	}
	if parsed.TraeEndpoint() != "https://trae.example.com" {
		t.Errorf("Trae 端点应去掉末尾斜杠，得到 %q", parsed.TraeEndpoint())
	}
}

func TestShowTraeAIModels(t *testing.T) {
	omitted, errParse := Parse([]byte("trae_console_email: user@example.com\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if !omitted.ShowTraeAIModels() {
		t.Error("未配置 trae_show_ai_models 时应默认显示 AI/ 模型")
	}
	enabled, errParse := Parse([]byte("trae_show_ai_models: true\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if !enabled.ShowTraeAIModels() {
		t.Error("trae_show_ai_models: true 应显示 AI/ 模型")
	}
	disabled, errParse := Parse([]byte("trae_show_ai_models: false\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if disabled.ShowTraeAIModels() {
		t.Error("trae_show_ai_models: false 应隐藏 AI/ 模型")
	}
}

func TestResolveTraeConsolePasswordPlaintext(t *testing.T) {
	cfg := Config{TraeConsolePassword: "secret"}
	password, errResolve := cfg.ResolveTraeConsolePassword()
	if errResolve != nil || password != "secret" {
		t.Fatalf("明文密码应原样返回，得到 %q err=%v", password, errResolve)
	}
}

func TestResolveTraeConsolePasswordEncrypted(t *testing.T) {
	t.Setenv(secretbox.EnvKey, "test-env-key")
	encrypted, errEncrypt := secretbox.Encrypt("console-password", "test-env-key")
	if errEncrypt != nil {
		t.Fatalf("encrypt: %v", errEncrypt)
	}
	cfg := Config{TraeConsolePassword: encrypted}
	password, errResolve := cfg.ResolveTraeConsolePassword()
	if errResolve != nil || password != "console-password" {
		t.Fatalf("密文应解密为原密码，得到 %q err=%v", password, errResolve)
	}
}

func TestResolveTraeConsolePasswordEncryptedWithoutKey(t *testing.T) {
	t.Setenv(secretbox.EnvKey, "")
	cfg := Config{TraeConsolePassword: secretbox.Prefix + "invalid"}
	if _, errResolve := cfg.ResolveTraeConsolePassword(); errResolve == nil {
		t.Fatal("缺少环境变量时解密应失败")
	}
}

func TestResolveTraeConsolePasswordWrongKey(t *testing.T) {
	encrypted, errEncrypt := secretbox.Encrypt("console-password", "key-a")
	if errEncrypt != nil {
		t.Fatalf("encrypt: %v", errEncrypt)
	}
	t.Setenv(secretbox.EnvKey, "key-b")
	cfg := Config{TraeConsolePassword: encrypted}
	if _, errResolve := cfg.ResolveTraeConsolePassword(); errResolve == nil {
		t.Fatal("错误密钥解密应失败")
	}
}

func TestParseDefaultRegion(t *testing.T) {
	parsed, errParse := Parse([]byte("glm_api_key: k\n"))
	if errParse != nil {
		t.Fatalf("解析失败: %v", errParse)
	}
	if parsed.GLMEndpoint() != "https://open.bigmodel.cn/api/monitor/usage/quota/limit" {
		t.Errorf("默认应为国内端点: %s", parsed.GLMEndpoint())
	}
}
