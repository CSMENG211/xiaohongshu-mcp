package browser

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/sirupsen/logrus"
	"github.com/xpzouying/headless_browser"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
)

var blockedMediaURLPatterns = []string{
	"*.jpg", "*.jpeg", "*.png", "*.gif", "*.webp", "*.avif", "*.heic", "*.bmp", "*.ico",
	"*.mp4", "*.m3u8", "*.ts", "*.webm", "*.flv", "*.mov", "*.m4s", "*.mp3", "*.aac",
	"*.woff", "*.woff2", "*.ttf", "*.otf",
	"*sns-webpic-*.xhscdn.com*",
	"*sns-img-*.xhscdn.com*",
	"*sns-video-*.xhscdn.com*",
	"*sns-avatar-*.xhscdn.com*",
	"*sns-na-*.xhscdn.com*",
	"*ci.xiaohongshu.com*",
	"*spectrum.xhscdn.com*",
	"*sns-*.rednotecdn.com*",
	"*ci.rednotecdn.com*",
	"*spectrum.rednotecdn.com*",
}

// Browser wraps headless_browser.Browser and optionally blocks media/image loading on new pages.
type Browser struct {
	*headless_browser.Browser
	blockMedia bool
}

// NewPage creates a new page and applies media/image network blocking when enabled.
func (b *Browser) NewPage() *rod.Page {
	page := b.Browser.NewPage()
	if !b.blockMedia {
		return page
	}
	if err := (proto.NetworkEnable{}).Call(page); err != nil {
		logrus.Warnf("failed to enable CDP network domain for media blocking: %v", err)
		return page
	}
	if err := (proto.NetworkSetBlockedURLs{Urls: blockedMediaURLPatterns}).Call(page); err != nil {
		logrus.Warnf("failed to set blocked media URLs: %v", err)
	}
	return page
}

type browserConfig struct {
	// fingerprintSeed 固定指纹 seed；>0 时钉死，同账号每次同一套指纹。0 = 每次随机。
	fingerprintSeed int
	// proxy 代理地址；非空时启用。
	proxy string
	// blockMedia blocks images, videos, and fonts to prevent renderer RAM spikes.
	blockMedia bool
}

type Option func(*browserConfig)

// WithProxy 设置代理（http/https/socks5）。空字符串视为不启用。
func WithProxy(proxy string) Option {
	return func(c *browserConfig) {
		c.proxy = proxy
	}
}

// WithFingerprintSeed 设置 seed，seed<=0 视为未设，回退每次随机。
func WithFingerprintSeed(seed int) Option {
	return func(c *browserConfig) {
		c.fingerprintSeed = seed
	}
}

// WithBlockMedia overrides whether images and media are blocked in Chromium.
func WithBlockMedia(enabled bool) Option {
	return func(c *browserConfig) {
		c.blockMedia = enabled
	}
}

func buildExtraFlags(blockMedia bool) map[string]string {
	extra := map[string]string{
		"fingerprint-brand": "Chrome",
	}
	if blockMedia {
		extra["blink-settings"] = "imagesEnabled=false"
		extra["autoplay-policy"] = "document-user-activation-required"
	}
	return extra
}

// maskProxyCredentials masks username and password in proxy URL for safe logging.
func maskProxyCredentials(proxyURL string) string {
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		return proxyURL
	}
	cred := "***"
	if _, hasPassword := u.User.Password(); hasPassword {
		cred = "***:***"
	}
	// 直接在原串替换 userinfo，避免 url.String() 把 * 编码成 %2A（日志变乱码）。
	return strings.Replace(proxyURL, u.User.String()+"@", cred+"@", 1)
}

func NewBrowser(headless bool, options ...Option) *Browser {
	cfg := &browserConfig{blockMedia: headless}
	for _, opt := range options {
		opt(cfg)
	}

	// 只用内置浏览器，没有别的来源。二进制必须显式传给 go-rod，
	// 否则 rod 会自行下载一个默认 Chromium：它不是内置浏览器，也不认识下面
	// 这些 flag（未知 flag 被静默忽略，日志照样打印 "fingerprint enabled"），
	// 属于无声降级。宁可不启动，也不启动一个不对的浏览器。
	binPath, err := EnsureBrowser()
	if err != nil {
		panic(fmt.Sprintf("内置浏览器不可用，拒绝启动: %v", err))
	}

	opts := []headless_browser.Option{
		headless_browser.WithHeadless(headless),
		// 用内置浏览器的默认配置，不强制 UA。
		headless_browser.WithFingerprint(""), // 空 = 按运行 OS 自动：Linux→windows，mac→macos
		headless_browser.WithStealthJS(false),
		headless_browser.WithLanguage("zh-CN"), // 面向小红书
		// 品牌报 Chrome。
		// 注：hardware-concurrency 不设，交给 seed 派生。
		headless_browser.WithExtraFlags(buildExtraFlags(cfg.blockMedia)),
	}
	opts = append(opts, headless_browser.WithChromeBinPath(binPath))

	// 代理（由调用方经 Option 传入，env 读取放在入口层）。
	if cfg.proxy != "" {
		opts = append(opts, headless_browser.WithProxy(cfg.proxy))
		logrus.Infof("Using proxy: %s", maskProxyCredentials(cfg.proxy))
	}

	// 固定指纹 seed（由调用方经 Option 传入，env 读取放在入口层）。
	if cfg.fingerprintSeed > 0 {
		opts = append(opts, headless_browser.WithFingerprintSeed(cfg.fingerprintSeed))
		logrus.Infof("fingerprint seed pinned: %d", cfg.fingerprintSeed)
	}

	// 加载 cookies
	cookiePath := cookies.GetCookiesFilePath()
	cookieLoader := cookies.NewLoadCookie(cookiePath)

	if data, err := cookieLoader.LoadCookies(); err == nil {
		opts = append(opts, headless_browser.WithCookies(string(data)))
		logrus.Debugf("loaded cookies from filesuccessfully")
	} else {
		logrus.Warnf("failed to load cookies: %v", err)
	}

	return &Browser{
		Browser:    headless_browser.New(opts...),
		blockMedia: cfg.blockMedia,
	}
}
