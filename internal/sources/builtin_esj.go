package sources

const builtinESJID int64 = 900000001

var builtinSources = []SourceMeta{
	{
		ID:                 builtinESJID,
		Name:               "ESJ Zone（日輕）",
		Lang:               "zh",
		BaseURL:            "https://www.esjzone.cc",
		IconURL:            "https://www.esjzone.cc/assets/img/favicon.png",
		ItemType:           2,
		SourceCodeLanguage: 1,
		SourceCodeURL:      "builtin://esjzone",
		Version:            "1.0.0",
		HasCloudflare:      false,
		Notes:              "內建免 Cloudflare 日輕翻譯站（熱門、最新、搜尋、目錄、正文與插圖）",
	},
}

const builtinESJCode = `
class DefaultExtension extends MProvider {
  constructor() {
    super();
    this.client = new Client();
  }
  get supportsLatest() { return true; }
  _base() {
    const mirror = (new SharedPreferences()).get("esj_domain");
    return mirror === "esjzone.one" ? "https://www.esjzone.one" : "https://www.esjzone.cc";
  }
  getSourcePreferences() {
    return [{
      key: "esj_domain",
      listPreference: {
        title: "鏡像網域",
        summary: "若主站連不上可切換鏡像",
        valueIndex: 0,
        entries: ["www.esjzone.cc", "www.esjzone.one"],
        entryValues: ["esjzone.cc", "esjzone.one"]
      }
    }];
  }
  getHeaders() {
    return { Referer: this._base() + "/" };
  }
  _abs(u) {
    if (!u) return "";
    if (/^https?:\/\//i.test(u)) return u;
    if (u.startsWith("//")) return "https:" + u;
    return this._base() + (u.startsWith("/") ? u : "/" + u);
  }
  _parseList(html) {
    const doc = new Document(html);
    const cards = doc.select(".card");
    const list = [];
    const seen = new Set();
    for (const c of cards) {
      const a = c.selectFirst(".card-title a");
      if (!a) continue;
      const name = (a.text || "").trim();
      const link = this._abs(a.attr("href"));
      if (!name || !link || seen.has(link)) continue;
      seen.add(link);
      const imgEl = c.selectFirst("img");
      let img = imgEl ? (imgEl.attr("data-src") || imgEl.attr("src") || "") : "";
      if (!img) {
        const lazy = c.selectFirst(".lazyload");
        if (lazy) img = lazy.attr("data-src") || "";
      }
      list.push({ name, link, imageUrl: this._abs(img) });
    }
    const next = doc.selectFirst(".pagination .next a, ul.pagination li a[rel='next']");
    return { list, hasNextPage: Boolean(next) || list.length >= 20 };
  }
  async getPopular(page) {
    const p = Math.max(1, Number(page) || 1);
    const res = await this.client.get(this._base() + "/list-11/" + p + ".html", this.getHeaders());
    return this._parseList(res.body);
  }
  async getLatestUpdates(page) {
    const p = Math.max(1, Number(page) || 1);
    const res = await this.client.get(this._base() + "/list-01/" + p + ".html", this.getHeaders());
    return this._parseList(res.body);
  }
  async search(query, page) {
    const q = String(query || "").trim();
    if (!q) return { list: [], hasNextPage: false };
    const p = Math.max(1, Number(page) || 1);
    const res = await this.client.get(this._base() + "/tags/" + encodeURIComponent(q) + "/" + p + ".html", this.getHeaders());
    return this._parseList(res.body);
  }
  async getDetail(url) {
    const target = this._abs(url);
    const res = await this.client.get(target, this.getHeaders());
    const doc = new Document(res.body);
    const titleEl = doc.selectFirst("h2.p-t-10, h2");
    const name = titleEl ? titleEl.text.trim() : "";
    const covEl = doc.selectFirst(".product-gallery img");
    const imageUrl = covEl ? this._abs(covEl.attr("src") || covEl.attr("data-src")) : "";
    const descEl = doc.selectFirst(".description");
    const description = descEl ? descEl.text.trim() : "";
    let author = "";
    for (const li of doc.select("ul.book-detail li")) {
      const t = (li.text || "").trim();
      if (t.includes("作者")) {
        author = t.replace(/^.*作者[：:]\s*/, "").trim();
        break;
      }
    }
    const genres = doc.select(".widget-tags a.tag").map(a => a.text.trim()).filter(Boolean);
    const chapters = [];
    for (const a of doc.select("#chapterList a")) {
      const chName = (a.text || "").trim();
      const href = this._abs(a.attr("href"));
      if (!chName || !href) continue;
      if (!href.includes("esjzone")) continue;
      chapters.push({ name: chName, url: href });
    }
    // Reverse to match Mangayomi newest-first convention
    chapters.reverse();
    return { name, link: target, imageUrl, author, description, genre: genres, status: 0, chapters };
  }
  async getHtmlContent(name, url) {
    const target = this._abs(url);
    const res = await this.client.get(target, this.getHeaders());
    const doc = new Document(res.body);
    const body = doc.selectFirst(".forum-content");
    if (!body) throw new Error("ESJ Zone 未找到章節內容");
    return "<article>" + body.innerHtml + "</article>";
  }
}
`

func builtinPluginCode(sourceCodeURL string) (string, bool) {
	if sourceCodeURL == "builtin://esjzone" {
		return builtinESJCode, true
	}
	return "", false
}
