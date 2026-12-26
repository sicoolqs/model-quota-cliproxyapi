// Package config 解析宿主传入的插件配置 YAML。
// 宿主把 plugins.configs.model-quota-cliproxyapi 下的字段标准化为 YAML 字节后传给
// plugin.register / plugin.reconfigure，本包只解析插件自有字段。
package config

import (
	"fmt"
	"strings"

	"model-quota-cliproxyapi/internal/secretbox"
	"gopkg.in/yaml.v3"
)

// Config 是插件自有的配置字段。宿主保留的 enabled/priority 由宿主自行处理。
type Config struct {
	// GLMAPIKey 是智谱开放平台的 API Key（含 Coding Plan 套餐用户）。
	GLMAPIKey string `yaml:"glm_api_key"`
	// GLMRegion 选择智谱站点：cn 使用 open.bigmodel.cn，intl 使用 api.z.ai。
	GLMRegion string `yaml:"glm_region"`
	// DeepSeekAPIKey 是 DeepSeek 开放平台的 API Key。
	DeepSeekAPIKey string `yaml:"deepseek_api_key"`
	// OpenCodeAPIKey 是 OpenCode Zen 的 API Key（Go 套餐用量与账户余额共用）。
	OpenCodeAPIKey string `yaml:"opencode_api_key"`
	// TraeConsoleEmail / TraeConsolePassword 用于登录 Trae 企业控制台，
	// 插件登录后缓存会话 Cookie 并查询额度，Cookie 失效时自动重登。
	TraeConsoleEmail    string `yaml:"trae_console_email"`
	TraeConsolePassword string `yaml:"trae_console_password"`
	// TraeBaseURL 是 Trae 企业控制台地址，留空使用官方默认值。
	TraeBaseURL string `yaml:"trae_base_url"`
	// TraeShowAIModels 控制 Trae 额度卡片是否显示名称以 "AI/" 开头的模型。
	// 未配置（nil）时默认显示，保持与历史版本一致。
	TraeShowAIModels *bool `yaml:"trae_show_ai_models"`
	// TimeoutSeconds 是单次上游查询的超时秒数，0 表示使用默认值。
	TimeoutSeconds int `yaml:"timeout_seconds"`
}

// DefaultTimeoutSeconds 是未配置超时时的默认值。
const DefaultTimeoutSeconds = 15

// Parse 从宿主传入的标准化 YAML 字节解析插件配置。
// 解析失败时返回错误，由调用方决定上报方式；空输入视为空配置。
func Parse(data []byte) (Config, error) {
	parsed := Config{}
	if len(data) == 0 {
		return parsed, nil
	}
	if errUnmarshal := yaml.Unmarshal(data, &parsed); errUnmarshal != nil {
		return Config{}, errUnmarshal
	}
	return parsed, nil
}

// GLMEndpoint 根据区域返回智谱用量查询接口地址。未知区域按国内处理。
func (c Config) GLMEndpoint() string {
	if c.GLMRegion == "intl" {
		return "https://api.z.ai/api/monitor/usage/quota/limit"
	}
	return "https://open.bigmodel.cn/api/monitor/usage/quota/limit"
}

// DeepSeekEndpoint 返回 DeepSeek 余额查询接口地址。
func (c Config) DeepSeekEndpoint() string {
	return "https://api.deepseek.com/user/balance"
}

// OpenCodeEndpoint 返回 OpenCode Zen Go 用量查询接口地址。
func (c Config) OpenCodeEndpoint() string {
	return "https://opencode.ai/zen/go/v1/usage"
}

// OpenCodeZenEndpoint 返回 OpenCode Zen 账户余额查询接口地址。
func (c Config) OpenCodeZenEndpoint() string {
	return "https://opencode.ai/console/api/billing/status"
}

// DefaultTraeBaseURL 是 Trae 企业控制台的默认地址。
const DefaultTraeBaseURL = "https://console.enterprise.trae.cn"

// TraeEndpoint 返回 Trae 企业控制台地址。
func (c Config) TraeEndpoint() string {
	if trimmed := strings.TrimRight(strings.TrimSpace(c.TraeBaseURL), "/"); trimmed != "" {
		return trimmed
	}
	return DefaultTraeBaseURL
}

// ShowTraeAIModels 返回是否在 Trae 额度卡片中显示 "AI/" 开头的模型。
// 未配置时默认 true，保持历史行为不变。
func (c Config) ShowTraeAIModels() bool {
	if c.TraeShowAIModels == nil {
		return true
	}
	return *c.TraeShowAIModels
}

// ResolveTraeConsolePassword 返回控制台登录密码。
// 配置值支持 enc:v1: 密文，此时使用环境变量 CPA_PLUGIN_SECRET_KEY 解密；
// 明文值原样返回，便于未启用加密的部署平滑迁移。
func (c Config) ResolveTraeConsolePassword() (string, error) {
	password := strings.TrimSpace(c.TraeConsolePassword)
	if password == "" {
		return "", fmt.Errorf("trae_console_password: 未配置控制台密码")
	}
	if !secretbox.IsEncrypted(password) {
		return password, nil
	}
	key, err := secretbox.KeyFromEnv()
	if err != nil {
		return "", fmt.Errorf("trae_console_password: 加密值需要设置环境变量 %s", secretbox.EnvKey)
	}
	plaintext, err := secretbox.Decrypt(password, key)
	if err != nil {
		return "", fmt.Errorf("trae_console_password: 无法使用 %s 解密", secretbox.EnvKey)
	}
	return plaintext, nil
}

// Timeout 返回有效的查询超时秒数。
func (c Config) Timeout() int {
	if c.TimeoutSeconds > 0 {
		return c.TimeoutSeconds
	}
	return DefaultTimeoutSeconds
}
