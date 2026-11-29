package config

type CatalogSource struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	Homepage     string `json:"homepage"`
	Scheme       string `json:"scheme"`
	ExtractRegex string `json:"extractRegex,omitempty"`
	Large        bool   `json:"large"`
}

func SourceCatalog() []CatalogSource {
	return []CatalogSource{
		{Name: "vakhov-http", URL: "https://vakhov.github.io/fresh-proxy-list/http.txt", Homepage: "https://github.com/vakhov/fresh-proxy-list", Scheme: "http"},
		{Name: "vakhov-socks4", URL: "https://vakhov.github.io/fresh-proxy-list/socks4.txt", Homepage: "https://github.com/vakhov/fresh-proxy-list", Scheme: "socks4"},
		{Name: "vakhov-socks5", URL: "https://raw.githubusercontent.com/vakhov/fresh-proxy-list/master/socks5.txt", Homepage: "https://github.com/vakhov/fresh-proxy-list", Scheme: "socks5"},
		{Name: "hideip-http", URL: "https://raw.githubusercontent.com/zloi-user/hideip.me/main/http.txt", Homepage: "https://github.com/zloi-user/hideip.me", Scheme: "http", ExtractRegex: `(?m)^([0-9.]+:[0-9]+):`},
		{Name: "hideip-socks5", URL: "https://raw.githubusercontent.com/zloi-user/hideip.me/main/socks5.txt", Homepage: "https://github.com/zloi-user/hideip.me", Scheme: "socks5", ExtractRegex: `(?m)^([0-9.]+:[0-9]+):`},
		{Name: "proxifly-http", URL: "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/http/data.txt", Homepage: "https://github.com/proxifly/free-proxy-list", Scheme: "http", Large: true},
		{Name: "proxifly-socks4", URL: "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks4/data.txt", Homepage: "https://github.com/proxifly/free-proxy-list", Scheme: "socks4", Large: true},
		{Name: "proxifly-socks5", URL: "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks5/data.txt", Homepage: "https://github.com/proxifly/free-proxy-list", Scheme: "socks5", Large: true},
	}
}
