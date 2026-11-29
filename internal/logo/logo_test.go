package logo

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"html"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// dataURLPrefix 标记 URL 是内联图片：管理面板把 metadata.Logo 原样写入 <img src>，
// 图标随插件产物分发，既不需要联网，也不依赖任何公开托管的文件。
const dataURLPrefix = "data:image/svg+xml;base64,"

var (
	namedColorPattern = regexp.MustCompile(`^[A-Za-z]+$`)
	colorFunctionName = regexp.MustCompile(`^(?:rgba?|hsla?)\(`)
)

// decodeURL 还原 data URL 携带的图标字节。
func decodeURL(t *testing.T) []byte {
	t.Helper()
	if !strings.HasPrefix(URL, dataURLPrefix) {
		t.Fatalf("URL = %.40q...，必须是 %q data URL，不能是外部网址", URL, dataURLPrefix)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(URL, dataURLPrefix))
	if err != nil {
		t.Fatalf("URL 不是合法的标准 base64: %v", err)
	}
	return raw
}

// TestURLIsEmbeddedSVG 确认 URL 内嵌的就是仓库里的唯一图标源文件，且素材是确定性的：
// 换行必须保持 LF（.gitattributes 已钉住），否则不同平台检出的 data URL 会不一致。
func TestURLIsEmbeddedSVG(t *testing.T) {
	raw := decodeURL(t)
	source, err := os.ReadFile("logo.svg")
	if err != nil {
		t.Fatalf("读取 logo.svg 失败: %v", err)
	}
	if !bytes.Equal(raw, source) {
		t.Fatalf("内嵌图标与 logo.svg 不一致：内嵌 %d 字节，文件 %d 字节", len(raw), len(source))
	}
	if bytes.Contains(raw, []byte("\r")) {
		t.Fatal("logo.svg 含 CR 换行：素材经 go:embed 逐字节内嵌，必须保持 LF（见 .gitattributes）")
	}
}

// TestURLSurvivesHostHTMLEscaping 模拟宿主下发插件列表前的转义
// （CPA internal/api/handlers/management/plugins.go → htmlsanitize.String）。
// 面板对该字段不做实体解码，所以图标只能以 base64 形式携带。
func TestURLSurvivesHostHTMLEscaping(t *testing.T) {
	if escaped := html.EscapeString(URL); escaped != URL {
		t.Fatalf("宿主转义会破坏图标：%.60q... 变为 %.60q...", URL, escaped)
	}
}

// TestLogoRenderableInPluginList 锁定管理面板插件列表对图标素材的硬性约束。
// 列表把图标放进 40×40（移动端 36×36）的圆角容器，img 为 object-fit: cover，
// 且不做深色主题反色：非方形会被裁切，透明底上的图形在深色主题下不可见。
func TestLogoRenderableInPluginList(t *testing.T) {
	root, tile, gradients := parseSVG(t, decodeURL(t))

	viewBox := parseLengths(t, "viewBox", attrValue(*root, "viewBox"))
	if len(viewBox) != 4 || viewBox[2] <= 0 || viewBox[2] != viewBox[3] {
		t.Fatalf("viewBox = %q，必须是正方形：列表用 object-fit: cover 裁切图标", attrValue(*root, "viewBox"))
	}
	if width, height := attrValue(*root, "width"), attrValue(*root, "height"); width != "" && height != "" && width != height {
		t.Fatalf("width/height = %q/%q，宽高比必须是 1:1", width, height)
	}

	if tile == nil || tile.Name.Local != "rect" {
		var name string
		if tile != nil {
			name = tile.Name.Local
		}
		t.Fatalf("logo.svg 的第一个图形必须是作为底板的 <rect>，得到 %q：透明底上的图形在深色主题下不可见", name)
	}
	// 底板要占满画布的大部分，四周只留少量边距，图标在列表里才足够醒目。
	box := parseLengths(t, "rect", attrValue(*tile, "x"), attrValue(*tile, "y"), attrValue(*tile, "width"), attrValue(*tile, "height"))
	if len(box) != 4 {
		t.Fatalf("底板的 x/y/width/height 无法解析为 4 个数值: %v", box)
	}
	if box[2]*box[3] < 0.7*viewBox[2]*viewBox[3] {
		t.Fatalf("底板 %v 只占画布面积的 %.0f%%，至少需要 70%%", box, 100*box[2]*box[3]/(viewBox[2]*viewBox[3]))
	}
	assertOpaque(t, *tile, gradients)
}

// parseSVG 校验图标是自包含、无脚本的 SVG 文档，并返回根元素、第一个可绘制图形与全部渐变色标。
func parseSVG(t *testing.T, raw []byte) (root, tile *xml.StartElement, gradients map[string][]map[string]string) {
	t.Helper()
	gradients = map[string][]map[string]string{}
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	depth, gradientDepth := 0, 0
	gradientID := ""
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("logo.svg 不是合法 XML: %v", err)
		}
		switch element := token.(type) {
		case xml.StartElement:
			depth++
			name := element.Name.Local
			if name == "script" || name == "image" || name == "foreignObject" {
				t.Fatalf("logo.svg 不允许 <%s>：图标必须是自包含的矢量图形", name)
			}
			switch {
			case depth == 1:
				if element.Name.Space != "http://www.w3.org/2000/svg" || name != "svg" {
					t.Fatalf("logo.svg 根元素是 <%s>，必须是 SVG 命名空间下的 <svg>", name)
				}
				root = &element
			case tile == nil && isPaintable(name):
				copied := element
				tile = &copied
			case name == "linearGradient" || name == "radialGradient":
				gradientID, gradientDepth = attrValue(element, "id"), depth
				gradients[gradientID] = nil
			case name == "stop" && gradientID != "":
				stop := map[string]string{}
				for _, attribute := range element.Attr {
					stop[attribute.Name.Local] = attribute.Value
				}
				gradients[gradientID] = append(gradients[gradientID], stop)
			}
			for _, attribute := range element.Attr {
				assertSafeAttribute(t, attribute)
			}
		case xml.CharData:
			if strings.Contains(string(element), "@import") {
				t.Fatal("logo.svg 含 @import：图标不得引入外部样式")
			}
			assertSelfContained(t, string(element))
		case xml.EndElement:
			if depth == gradientDepth {
				gradientID = ""
			}
			depth--
		}
	}
	if root == nil {
		t.Fatal("logo.svg 没有 <svg> 根元素")
	}
	return root, tile, gradients
}

// assertSafeAttribute 拒绝事件处理属性、外部资源引用与任何 http(s) 地址；
// xmlns 声明只是命名空间标识符，不会被加载。
func assertSafeAttribute(t *testing.T, attribute xml.Attr) {
	t.Helper()
	name := attribute.Name.Local
	value := attribute.Value
	if strings.HasPrefix(name, "on") {
		t.Fatalf("logo.svg 含事件处理属性 %s=%q：图标不得携带脚本", name, value)
	}
	if name == "xmlns" || strings.HasPrefix(name, "xmlns:") {
		return
	}
	if (name == "href" || name == "src") && !strings.HasPrefix(value, "#") {
		t.Fatalf("logo.svg 引用了外部资源 %s=%q", name, value)
	}
	assertSelfContained(t, value)
}

// assertSelfContained 拒绝任何 http(s) 地址；url(...) 只能引用文档内的片段或 data URL。
func assertSelfContained(t *testing.T, value string) {
	t.Helper()
	if strings.Contains(value, "http://") || strings.Contains(value, "https://") {
		t.Fatalf("logo.svg 含外部地址 %q：图标必须自包含", value)
	}
	for _, reference := range strings.Split(value, "url(")[1:] {
		reference = strings.TrimLeft(reference, " \t\r\n\"'")
		if !strings.HasPrefix(reference, "#") && !strings.HasPrefix(reference, "data:") {
			t.Fatalf("logo.svg 的 url(%s…) 不是文档内引用", reference)
		}
	}
}

// isPaintable 判断元素是否会在画布上留下图形；defs、分组、渐变与样式本身不算。
func isPaintable(name string) bool {
	switch name {
	case "rect", "circle", "ellipse", "line", "polyline", "polygon", "path", "text":
		return true
	}
	return false
}

// attrValue 返回元素的指定属性；未声明时返回空串。
func attrValue(element xml.StartElement, name string) string {
	for _, attribute := range element.Attr {
		if attribute.Name.Local == name {
			return attribute.Value
		}
	}
	return ""
}

// assertOpaque 要求底板自身及其填充（纯色，或渐变的每个色标）都不透明。
func assertOpaque(t *testing.T, tile xml.StartElement, gradients map[string][]map[string]string) {
	t.Helper()
	assertNotFaint(t, "opacity", attrValue(tile, "opacity"))
	assertNotFaint(t, "fill-opacity", attrValue(tile, "fill-opacity"))
	fill := attrValue(tile, "fill")
	if !strings.HasPrefix(fill, "url(") || !strings.HasSuffix(fill, ")") {
		assertOpaqueColor(t, fill)
		return
	}
	id := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(fill, "url("), ")"), "\"'")
	if !strings.HasPrefix(id, "#") {
		t.Fatalf("底板填充 %q 引用的不是文档内渐变", fill)
	}
	stops := gradients[strings.TrimPrefix(id, "#")]
	if len(stops) == 0 {
		t.Fatalf("底板引用的渐变 %s 不存在或没有色标", id)
	}
	for _, stop := range stops {
		assertOpaqueColor(t, stop["stop-color"])
		assertNotFaint(t, "stop-opacity", stop["stop-opacity"])
	}
}

// assertNotFaint 拒绝把不透明度调低的写法（数值 0–1 或百分比）；未声明视为不透明。
func assertNotFaint(t *testing.T, label, value string) {
	t.Helper()
	if value != "" && parseLengths(t, label, value)[0] < 0.9 {
		t.Fatalf("底板的 %s = %q：面板不做深色主题反色，底板必须不透明", label, value)
	}
}

// assertOpaqueColor 只接受能确认不透明的颜色写法：#hex（无 alpha 分量或 alpha 为满）、
// 命名颜色、逗号语法的 rgb()/hsl()；无法判断的写法一律拒绝。
func assertOpaqueColor(t *testing.T, color string) {
	t.Helper()
	switch {
	case color == "" || color == "none" || strings.HasPrefix(color, "transparent"):
		t.Fatalf("底板颜色 %q 是透明的", color)
	case strings.HasPrefix(color, "#"):
		hex := color[1:]
		var alpha string
		switch len(hex) {
		case 3, 6:
		case 4:
			alpha = hex[3:]
		case 8:
			alpha = hex[6:]
		default:
			t.Fatalf("无法识别的底板颜色 %q", color)
		}
		if alpha != "" && !strings.EqualFold(alpha, strings.Repeat("f", len(alpha))) {
			t.Fatalf("底板颜色 %q 是半透明的", color)
		}
	case namedColorPattern.MatchString(color):
	case colorFunctionName.MatchString(color):
		parts := strings.Split(strings.TrimRight(color[strings.Index(color, "(")+1:], ") "), ",")
		switch len(parts) {
		case 3:
		case 4:
			assertNotFaint(t, "底板颜色 "+color+" 的 alpha", parts[3])
		default:
			t.Fatalf("无法识别的底板颜色 %q", color)
		}
	default:
		t.Fatalf("无法识别的底板颜色 %q", color)
	}
}

// parseLengths 把逐个传入、以空白分隔的数值解析为浮点数；空串按 0 处理（SVG 几何属性的默认值），
// 百分比换算为 0–1。
func parseLengths(t *testing.T, label string, values ...string) []float64 {
	t.Helper()
	var raw []string
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			raw = append(raw, "0")
			continue
		}
		raw = append(raw, strings.Fields(value)...)
	}
	numbers := make([]float64, len(raw))
	for index, value := range raw {
		number, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
		if err != nil {
			t.Fatalf("logo.svg 的 %s 含无法解析的数值 %q", label, value)
		}
		if strings.HasSuffix(value, "%") {
			number /= 100
		}
		numbers[index] = number
	}
	return numbers
}
