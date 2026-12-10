import type {
  BrowsePage,
  BrowseQuery,
  CatalogCard,
  EpisodeItem,
  EpisodePage,
  EpisodeResolve,
  FeedSection,
  HomeFeed,
  LineOption,
  ResolvedStream,
  Suggestion,
  WorkDetail,
} from "../../types/mydouyin-plugin";

const USER_AGENT = "MyDouyin-Radio/0.1.0";
const MIRROR_KV_KEY = "radio_working_mirror";
const DEFAULT_MIRRORS = [
  "https://de1.api.radio-browser.info",
  "https://fi1.api.radio-browser.info",
  "https://all.api.radio-browser.info",
  "https://at1.api.radio-browser.info",
  "https://nl1.api.radio-browser.info",
];

const API_TIMEOUT_MS = 8000;
const PLAYLIST_TIMEOUT_MS = 4000;
const CLICK_PING_TIMEOUT_MS = 1500;
const MAX_STATION_CACHE = 500;

interface RadioStation {
  stationuuid: string;
  name: string;
  url: string;
  url_resolved: string;
  homepage?: string;
  favicon?: string;
  tags?: string;
  country?: string;
  countrycode?: string;
  state?: string;
  language?: string;
  languagecodes?: string;
  votes?: number;
  codec?: string;
  bitrate?: number;
  hls?: number;
  lastcheckok?: number;
  clickcount?: number;
  clicktrend?: number;
}

const COUNTRY_LABELS: Record<string, string> = {
  CN: "中国大陆",
  HK: "中国香港",
  TW: "中国台湾",
  MO: "中国澳门",
  SG: "新加坡",
  MY: "马来西亚",
  US: "美国",
  GB: "英国",
  JP: "日本",
  KR: "韩国",
  DE: "德国",
  FR: "法国",
  CA: "加拿大",
  AU: "澳大利亚",
  RU: "俄罗斯",
  ES: "西班牙",
  IT: "意大利",
  NL: "荷兰",
  CH: "瑞士",
  SE: "瑞典",
  BR: "巴西",
  IN: "印度",
};

const POPULAR_SUGGESTIONS: Suggestion[] = [
  { label: "中国之声", subtitle: "华语新闻广播" },
  { label: "BBC World Service", subtitle: "英国国际新闻" },
  { label: "Radio Paradise", subtitle: "320k 无广告精选音乐" },
  { label: "NHK", subtitle: "日本公共广播" },
  { label: "Jazz", subtitle: "爵士音乐电台" },
  { label: "Classical", subtitle: "古典交响乐" },
  { label: "Lo-Fi", subtitle: "专注学习轻音乐" },
  { label: "France Info", subtitle: "法国新闻电台" },
];

const stationCache = new Map<string, RadioStation>();

function cacheStation(st: RadioStation): void {
  const id = (st.stationuuid || "").trim();
  if (!id) return;
  if (stationCache.size >= MAX_STATION_CACHE) {
    const firstKey = stationCache.keys().next().value;
    if (firstKey !== undefined) {
      stationCache.delete(firstKey);
    }
  }
  stationCache.set(id, st);
}

function cleanURL(raw?: string): string {
  const s = (raw || "").trim();
  if (!s) return "";
  const lower = s.toLowerCase();
  if (lower.startsWith("http://") || lower.startsWith("https://")) {
    return s;
  }
  return "";
}

function isDefaultMirror(base: string): boolean {
  const norm = base.replace(/\/+$/, "").toLowerCase();
  return DEFAULT_MIRRORS.some((m) => m.toLowerCase() === norm);
}

function mirrorCandidates(): string[] {
  const cfgBase = (host.config().baseUrl || "").trim().replace(/\/+$/, "");
  if (cfgBase && !isDefaultMirror(cfgBase)) {
    return [cfgBase];
  }
  const out: string[] = [];
  const push = (u: string) => {
    const norm = u.trim().replace(/\/+$/, "");
    if (norm && !out.includes(norm)) {
      out.push(norm);
    }
  };
  const cached = (host.kvGet(MIRROR_KV_KEY) || "").trim();
  if (cached && isDefaultMirror(cached)) {
    push(cached);
  }
  if (cfgBase) {
    push(cfgBase);
  }
  for (const m of DEFAULT_MIRRORS) {
    push(m);
  }
  return out;
}

async function fetchWithTimeout(
  url: string,
  init: RequestInit,
  timeoutMs: number
): Promise<Response> {
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs);
  try {
    return await fetch(url, { ...init, signal: ac.signal });
  } finally {
    clearTimeout(timer);
  }
}

async function apiGetJSON<T>(
  path: string,
  params?: Record<string, string | number | boolean | undefined>
): Promise<{ data: T; mirror: string }> {
  const qs = new URLSearchParams();
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v === undefined || v === "") continue;
      qs.set(k, String(v));
    }
  }
  const suffix = qs.toString() ? `${path}?${qs.toString()}` : path;
  const mirrors = mirrorCandidates();
  let lastErr: Error | null = null;

  for (const mirror of mirrors) {
    const fullURL = `${mirror}${suffix}`;
    try {
      const resp = await fetchWithTimeout(
        fullURL,
        {
          method: "GET",
          headers: {
            "User-Agent": USER_AGENT,
            Accept: "application/json",
          },
        },
        API_TIMEOUT_MS
      );
      if (resp.status === 429 || resp.status >= 500) {
        lastErr = new Error(`radio-browser HTTP ${resp.status} from ${mirror}`);
        continue;
      }
      if (!resp.ok) {
        throw new Error(`radio-browser HTTP ${resp.status} for ${path}`);
      }
      const data = (await resp.json()) as T;
      if (isDefaultMirror(mirror)) {
        host.kvSet(MIRROR_KV_KEY, mirror);
      }
      return { data, mirror };
    } catch (err) {
      lastErr = err instanceof Error ? err : new Error(String(err));
    }
  }
  throw lastErr || new Error("radio-browser API unavailable");
}

function normalizeCodec(raw?: string): string {
  const c = (raw || "").trim().toUpperCase();
  if (!c || c === "UNKNOWN") return "";
  return c;
}

function isHLSStream(rawURL: string, st?: RadioStation): boolean {
  if (st && st.hls === 1) return true;
  const codec = normalizeCodec(st?.codec);
  if (codec === "HLS") return true;
  try {
    const u = new URL(rawURL);
    const p = u.pathname.toLowerCase();
    if (p.endsWith(".m3u8") || p.includes(".m3u8/")) return true;
    if (u.search.toLowerCase().includes(".m3u8")) return true;
  } catch {
    const lower = rawURL.toLowerCase();
    if (lower.includes(".m3u8")) return true;
  }
  return false;
}

function isPlaylistWrapper(rawURL: string): boolean {
  try {
    const p = new URL(rawURL).pathname.toLowerCase();
    return p.endsWith(".pls") || p.endsWith(".m3u");
  } catch {
    const lower = rawURL.toLowerCase().split("?")[0];
    return lower.endsWith(".pls") || lower.endsWith(".m3u");
  }
}

function parsePlaylistText(body: string): string[] {
  const urls: string[] = [];
  const seen = new Set<string>();
  const add = (candidate: string) => {
    const c = cleanURL(candidate);
    if (c && !seen.has(c)) {
      seen.add(c);
      urls.push(c);
    }
  };
  for (const rawLine of body.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#") || line.startsWith(";")) continue;
    const plsMatch = /^file\d+\s*=\s*(.+)$/i.exec(line);
    if (plsMatch) {
      add(plsMatch[1]);
      continue;
    }
    if (/^https?:\/\//i.test(line)) {
      add(line);
    }
  }
  return urls;
}

async function expandStreamURL(rawURL: string): Promise<string[]> {
  const cleaned = cleanURL(rawURL);
  if (!cleaned) return [];
  if (!isPlaylistWrapper(cleaned)) {
    return [cleaned];
  }
  try {
    const resp = await fetchWithTimeout(
      cleaned,
      {
        method: "GET",
        headers: { "User-Agent": USER_AGENT },
      },
      PLAYLIST_TIMEOUT_MS
    );
    if (!resp.ok) {
      return [cleaned];
    }
    const text = await resp.text();
    const extracted = parsePlaylistText(text);
    return extracted.length > 0 ? extracted : [cleaned];
  } catch {
    return [cleaned];
  }
}

function countryLabel(st: RadioStation): string {
  const cc = (st.countrycode || "").trim().toUpperCase();
  if (cc && COUNTRY_LABELS[cc]) {
    return COUNTRY_LABELS[cc];
  }
  return (st.country || "").trim();
}

function splitTags(raw?: string): string[] {
  if (!raw) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const part of raw.split(",")) {
    const t = part.trim();
    if (!t || t.length > 28) continue;
    const key = t.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(t);
    if (out.length >= 6) break;
  }
  return out;
}

function stationQualityBadge(st: RadioStation): string {
  const codec = normalizeCodec(st.codec);
  const br = Number(st.bitrate || 0);
  const hls = st.hls === 1;
  const parts: string[] = [];
  if (hls) {
    parts.push("HLS");
  } else if (codec) {
    parts.push(codec);
  }
  if (br > 0) {
    parts.push(`${br}k`);
  }
  if (parts.length === 0) {
    return "直播";
  }
  return parts.join(" · ");
}

function stationStreamURL(st: RadioStation): string {
  return cleanURL(st.url_resolved) || cleanURL(st.url);
}

function filterValidStations(list: RadioStation[]): RadioStation[] {
  if (!Array.isArray(list)) return [];
  const out: RadioStation[] = [];
  const seenUUID = new Set<string>();
  const seenURL = new Set<string>();
  for (const st of list) {
    if (!st || typeof st !== "object") continue;
    const uuid = (st.stationuuid || "").trim();
    const name = (st.name || "").trim();
    const stream = stationStreamURL(st);
    if (!uuid || !name || !stream) continue;
    if (seenUUID.has(uuid)) continue;
    const urlKey = stream.toLowerCase();
    if (seenURL.has(urlKey)) continue;
    seenUUID.add(uuid);
    seenURL.add(urlKey);
    cacheStation(st);
    out.push(st);
  }
  return out;
}

function stationToCard(st: RadioStation): CatalogCard {
  const uuid = (st.stationuuid || "").trim();
  const title = (st.name || "").trim() || uuid;
  const area = countryLabel(st);
  const tags = splitTags(st.tags);
  const favicon = cleanURL(st.favicon);
  const lang = (st.language || "").trim();
  const votes = Number(st.votes || 0);
  const clicks = Number(st.clickcount || 0);
  const remarks = stationQualityBadge(st);

  const descParts: string[] = [];
  if (area) {
    const state = (st.state || "").trim();
    descParts.push(state ? `${area} · ${state}` : area);
  }
  if (lang) descParts.push(`语言：${lang}`);
  if (remarks) descParts.push(`音质：${remarks}`);
  if (votes > 0) descParts.push(`赞同：${votes}`);

  return {
    id: uuid,
    work_id: uuid,
    title,
    content_kind: "radio",
    area,
    language: lang,
    genres: tags.slice(0, 3),
    poster_url: favicon,
    remarks,
    description: descParts.join(" | "),
    heat_value: votes || clicks,
    playable: true,
  };
}

function buildStationDescription(st: RadioStation): string {
  const lines: string[] = [];
  const area = countryLabel(st);
  const state = (st.state || "").trim();
  if (area || state) {
    lines.push(`地区：${[area, state].filter(Boolean).join(" / ")}`);
  }
  const lang = (st.language || "").trim();
  if (lang) {
    lines.push(`语言：${lang}`);
  }
  const codec = normalizeCodec(st.codec);
  const br = Number(st.bitrate || 0);
  const fmtParts: string[] = [];
  if (st.hls === 1) fmtParts.push("HLS");
  if (codec && codec !== "HLS") fmtParts.push(codec);
  if (br > 0) fmtParts.push(`${br} kbps`);
  if (fmtParts.length > 0) {
    lines.push(`流格式：${fmtParts.join(" · ")}`);
  }
  const tags = splitTags(st.tags);
  if (tags.length > 0) {
    lines.push(`标签：${tags.join(" / ")}`);
  }
  const stats: string[] = [];
  if ((st.votes || 0) > 0) stats.push(`热门投票 ${st.votes}`);
  if ((st.clickcount || 0) > 0) stats.push(`近期收听 ${st.clickcount}`);
  if (stats.length > 0) {
    lines.push(`热度：${stats.join(" · ")}`);
  }
  const home = cleanURL(st.homepage);
  if (home) {
    lines.push(`官网：${home}`);
  }
  return lines.join("\n");
}

function mapSortOrder(rawSort?: string, fallbackOrder = "votes"): string {
  const s = (rawSort || "").trim().toLowerCase();
  switch (s) {
    case "clickcount":
      return "clickcount";
    case "clicktrend":
      return "clicktrend";
    case "bitrate":
      return "bitrate";
    case "votes":
      return "votes";
    case "trending":
    case "heat_desc":
    case "":
      return fallbackOrder;
    default:
      return fallbackOrder;
  }
}

function isCountryCode(val: string): boolean {
  return /^[A-Za-z]{2}$/.test(val.trim());
}

async function fetchStationsSearch(
  params: Record<string, string | number | boolean | undefined>
): Promise<RadioStation[]> {
  const { data } = await apiGetJSON<RadioStation[]>("/json/stations/search", {
    hidebroken: true,
    ...params,
  });
  return filterValidStations(data);
}

async function loadStationByUUID(uuid: string): Promise<RadioStation> {
  const id = (uuid || "").trim();
  if (!id) {
    throw new Error("缺少电台 stationuuid");
  }
  const cached = stationCache.get(id);
  try {
    const { data } = await apiGetJSON<RadioStation[]>("/json/stations/byuuid", {
      uuids: id,
    });
    if (Array.isArray(data) && data.length > 0 && data[0]) {
      cacheStation(data[0]);
      return data[0];
    }
  } catch (err) {
    if (cached) return cached;
    throw err;
  }
  if (cached) return cached;
  throw new Error(`未找到电台 ${id}`);
}

async function pingStationClick(uuid: string): Promise<void> {
  const id = (uuid || "").trim();
  if (!id) return;
  const mirrors = mirrorCandidates();
  if (mirrors.length === 0) return;
  try {
    await fetchWithTimeout(
      `${mirrors[0]}/json/url/${encodeURIComponent(id)}`,
      {
        method: "GET",
        headers: { "User-Agent": USER_AGENT },
      },
      CLICK_PING_TIMEOUT_MS
    );
  } catch {
    // Best-effort Radio Browser telemetry ping; never fail playback.
  }
}

function formatLineLabel(prefix: string, streamURL: string, st: RadioStation): string {
  const codec = normalizeCodec(st.codec);
  const br = Number(st.bitrate || 0);
  const hls = isHLSStream(streamURL, st);
  const detail: string[] = [];
  if (hls) {
    detail.push("HLS");
  } else if (codec) {
    detail.push(codec);
  }
  if (br > 0) {
    detail.push(`${br}kbps`);
  }
  if (detail.length === 0) {
    return prefix;
  }
  return `${prefix} · ${detail.join(" ")}`;
}

async function buildStationLines(st: RadioStation): Promise<LineOption[]> {
  const rawPrimary = cleanURL(st.url_resolved);
  const rawFallback = cleanURL(st.url);

  const candidates: Array<{ url: string; primary: boolean }> = [];
  const seen = new Set<string>();
  const addExpanded = async (raw: string, primary: boolean) => {
    if (!raw) return;
    const expanded = await expandStreamURL(raw);
    for (const u of expanded) {
      const key = u.toLowerCase();
      if (!seen.has(key)) {
        seen.add(key);
        candidates.push({ url: u, primary });
      }
    }
  };

  await addExpanded(rawPrimary, true);
  if (rawFallback && rawFallback.toLowerCase() !== rawPrimary.toLowerCase()) {
    await addExpanded(rawFallback, candidates.length === 0);
  }

  // Prefer HTTPS candidates first when both HTTP and HTTPS mirror the same station,
  // while keeping primary url_resolved precedence when schemes match.
  const lines: LineOption[] = [];
  const quality = stationQualityBadge(st);
  candidates.forEach((cand, idx) => {
    const hls = isHLSStream(cand.url, st);
    const urlKind = hls ? "live_hls" : "live_audio";
    const isPrimary = idx === 0;
    const provId = isPrimary ? "primary" : idx === 1 ? "fallback" : `fallback-${idx}`;
    const prefix = isPrimary ? "主线路" : idx === 1 ? "备用线路" : `备用线路 ${idx}`;
    lines.push({
      id: provId,
      provider_id: provId,
      label: formatLineLabel(prefix, cand.url, st),
      url: cand.url,
      url_kind: urlKind,
      resolve_required: false,
      preference_weight: isPrimary ? 100 : Math.max(10, 80 - idx * 10),
      quality,
    });
  });
  return lines;
}

export async function homeFeed(_cursor: string): Promise<HomeFeed> {
  const shelfDefs: Array<{
    id: string;
    title: string;
    subtitle: string;
    load: () => Promise<RadioStation[]>;
  }> = [
    {
      id: "cn_hot",
      title: "华语热门电台",
      subtitle: "中国大陆、港澳台与海外华语直播广播",
      load: () =>
        fetchStationsSearch({
          language: "chinese",
          order: "clickcount",
          reverse: true,
          limit: 16,
        }),
    },
    {
      id: "global_top",
      title: "全球高赞广播",
      subtitle: "Radio Browser 全球听众票选热门电台",
      load: async () => {
        const { data } = await apiGetJSON<RadioStation[]>("/json/stations/topvote/16", {
          hidebroken: true,
        });
        return filterValidStations(data);
      },
    },
    {
      id: "music_chill",
      title: "音乐与轻音乐",
      subtitle: "流行、古典、爵士与全天候背景音乐台",
      load: () =>
        fetchStationsSearch({
          tag: "music",
          order: "votes",
          reverse: true,
          limit: 16,
        }),
    },
    {
      id: "news_talk",
      title: "新闻与谈话",
      subtitle: "即时资讯、公共广播与财经深度节目",
      load: () =>
        fetchStationsSearch({
          tag: "news",
          order: "clickcount",
          reverse: true,
          limit: 16,
        }),
    },
    {
      id: "hifi_picks",
      title: "高码率精选",
      subtitle: "192kbps 及以上高音质无损 / AAC / MP3 电台",
      load: () =>
        fetchStationsSearch({
          bitrateMin: 192,
          order: "votes",
          reverse: true,
          limit: 16,
        }),
    },
  ];

  let firstErr: Error | null = null;
  const results = await Promise.all(
    shelfDefs.map(async (def) => {
      try {
        const stations = await def.load();
        return { def, stations };
      } catch (err) {
        if (!firstErr) {
          firstErr = err instanceof Error ? err : new Error(String(err));
        }
        return { def, stations: [] as RadioStation[] };
      }
    })
  );

  const sections: FeedSection[] = [];
  for (const { def, stations } of results) {
    if (stations.length === 0) continue;
    sections.push({
      id: def.id,
      type: "radio_shelf",
      title: def.title,
      subtitle: def.subtitle,
      cards: stations.slice(0, 12).map(stationToCard),
    });
  }

  if (sections.length === 0 && firstErr) {
    throw firstErr;
  }

  return {
    sections,
    has_more: false,
  };
}

export async function browseCatalog(q: BrowseQuery): Promise<BrowsePage> {
  const page = Math.max(1, Number(q?.page || 1));
  const limit = Math.min(50, Math.max(1, Number(q?.limit || 24)));
  const offset = (page - 1) * limit;
  const queryText = (q?.query || "").trim();

  if (queryText) {
    const rawName = await fetchStationsSearch({
      name: queryText,
      order: "clickcount",
      reverse: true,
      offset,
      limit: limit + 1,
    });
    let combined = rawName;
    if (page === 1 && rawName.length < limit) {
      try {
        const byTag = await fetchStationsSearch({
          tag: queryText.toLowerCase(),
          order: "votes",
          reverse: true,
          limit,
        });
        const seen = new Set(rawName.map((s) => s.stationuuid));
        for (const st of byTag) {
          if (!seen.has(st.stationuuid)) {
            seen.add(st.stationuuid);
            combined.push(st);
          }
        }
      } catch {
        // Keep primary name search results if tag fallback fails.
      }
    }
    const hasMore = rawName.length > limit;
    return {
      cards: combined.slice(0, limit).map(stationToCard),
      page,
      has_more: hasMore,
    };
  }

  const kind = (q?.kind || "").trim().toLowerCase();
  const filters = q?.filters || {};
  const area = (q?.area || filters.area || "").trim();
  const genre = (q?.genre || filters.genre || "").trim();
  const language = (filters.language || "").trim();
  const codec = (filters.codec || "").trim();
  const fallbackOrder = kind === "news" ? "clickcount" : "votes";
  const order = mapSortOrder(q?.sort || filters.sort, fallbackOrder);

  const params: Record<string, string | number | boolean | undefined> = {
    order,
    reverse: true,
    offset,
    limit: limit + 1,
  };

  if (kind === "cn") {
    if (isCountryCode(area)) {
      params.countrycode = area.toUpperCase();
    } else {
      params.language = "chinese";
    }
    if (genre) {
      params.tag = genre;
    }
  } else if (kind === "music") {
    params.tag = genre || "music";
    if (isCountryCode(area)) {
      params.countrycode = area.toUpperCase();
    }
  } else if (kind === "news") {
    params.tag = genre || "news";
    if (isCountryCode(area)) {
      params.countrycode = area.toUpperCase();
    } else if (area) {
      params.language = area.toLowerCase();
    }
  } else {
    if (isCountryCode(area)) {
      params.countrycode = area.toUpperCase();
    } else if (area) {
      params.language = area.toLowerCase();
    }
    if (genre) {
      params.tag = genre;
    }
  }

  if (language && !params.language) {
    params.language = language.toLowerCase();
  }
  if (codec) {
    params.codec = codec.toUpperCase();
  }

  const stations = await fetchStationsSearch(params);
  const hasMore = stations.length > limit;
  return {
    cards: stations.slice(0, limit).map(stationToCard),
    page,
    has_more: hasMore,
  };
}

export async function suggest(prefix: string): Promise<Suggestion[]> {
  const q = (prefix || "").trim();
  if (!q) {
    return POPULAR_SUGGESTIONS;
  }
  try {
    const stations = await fetchStationsSearch({
      name: q,
      order: "clickcount",
      reverse: true,
      limit: 8,
    });
    const out: Suggestion[] = stations.map((st) => {
      const subParts = [countryLabel(st), stationQualityBadge(st)].filter(Boolean);
      return {
        label: st.name.trim(),
        subtitle: subParts.join(" · "),
        variant_id: st.stationuuid,
        playable: true,
      };
    });
    if (out.length > 0) {
      return out;
    }
  } catch {
    // Fall back to filtered local suggestions if network errors while typing.
  }
  const lower = q.toLowerCase();
  return POPULAR_SUGGESTIONS.filter(
    (s) => s.label.toLowerCase().includes(lower) || (s.subtitle || "").toLowerCase().includes(lower)
  );
}

export async function detail(stationUuid: string): Promise<WorkDetail> {
  const st = await loadStationByUUID(stationUuid);
  const card = stationToCard(st);
  const desc = buildStationDescription(st);
  return {
    card,
    description: desc,
    current_episode_count: 1,
    total_episode_count: 1,
    episode_progress_text: "正在直播",
  };
}

export async function episodes(
  stationUuid: string,
  offset: number,
  _limit: number
): Promise<EpisodePage> {
  const id = (stationUuid || "").trim();
  if (!id || offset > 0) {
    return { episodes: [], offset: Math.max(0, offset || 0), limit: 1, total_count: id ? 1 : 0, has_more: false };
  }
  const item: EpisodeItem = {
    id,
    number: 1,
    title: "正在直播",
    token: id,
  };
  return {
    episodes: [item],
    offset: 0,
    limit: 1,
    total_count: 1,
    has_more: false,
  };
}

export async function allEpisodes(stationUuid: string): Promise<EpisodeItem[]> {
  const id = (stationUuid || "").trim();
  if (!id) return [];
  return [
    {
      id,
      number: 1,
      title: "正在直播",
      token: id,
    },
  ];
}

export async function resolveEpisode(episodeToken: string): Promise<EpisodeResolve> {
  const st = await loadStationByUUID(episodeToken);
  const lines = await buildStationLines(st);
  if (lines.length === 0) {
    throw new Error("该电台暂无可用直播音频流地址");
  }
  return {
    episode_id: st.stationuuid,
    episode_token: st.stationuuid,
    display_name: "正在直播",
    episode_number: 1,
    lines,
  };
}

export async function resolvePlayable(
  episodeToken: string,
  preferredProviderId: string
): Promise<ResolvedStream> {
  const st = await loadStationByUUID(episodeToken);
  const [lines] = await Promise.all([
    buildStationLines(st),
    pingStationClick(st.stationuuid),
  ]);
  if (lines.length === 0) {
    throw new Error("该电台暂无可用直播音频流地址");
  }
  const pref = (preferredProviderId || "").trim().toLowerCase();
  let chosen = lines[0];
  if (pref) {
    const matched = lines.find(
      (l) => l.provider_id.toLowerCase() === pref || l.id.toLowerCase() === pref
    );
    if (matched) {
      chosen = matched;
    }
  }
  return {
    stream_url: chosen.url,
    url_kind: chosen.url_kind,
    is_live: true,
    provider_id: chosen.provider_id,
    label: chosen.label,
    headers: {
      "User-Agent": USER_AGENT,
    },
    episode_id: st.stationuuid,
    episode_token: st.stationuuid,
    display_name: "正在直播",
    lines,
  };
}
