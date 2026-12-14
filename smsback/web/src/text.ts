// Zero-regex utilities for SMS segment counting, search term parsing,
// rich SMS rendering (URL links + click-to-copy numbers), and date formatting.

export type SmsSegmentToken =
  | { type: 'text'; text: string }
  | { type: 'url'; text: string; href: string }
  | { type: 'number'; text: string };

const ALWAYS_ALLOWED_TLDS = new Set([
  'com',
  'cn',
  'net',
  'org',
  'edu',
  'gov',
  'io',
  'co',
  'cc',
  'vip',
  'top',
  'xyz',
  'club',
  'info',
  'biz',
  'app',
  'dev',
  'shop',
  'store',
  'site',
  'online',
  'tech',
  'icu',
  'wang',
  'xin',
  'ltd',
  'hk',
  'tw',
  'uk',
  'jp',
  'de',
  'fr',
  'kr',
  'sg',
  'au',
  'ca',
  'ai',
  'tv',
]);

const PATH_REQUIRED_TLDS = new Set([
  'ly',
  'me',
  'to',
  'gl',
  'be',
  'im',
  'la',
  'so',
  'gg',
  'ms',
  'in',
]);

const NUMERIC_SLD_TLDS = new Set(['com', 'cn', 'net', 'org']);

function isAsciiDigit(ch: string): boolean {
  return ch >= '0' && ch <= '9';
}

function isAsciiAlpha(ch: string): boolean {
  return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z');
}

function isAsciiAlphaNum(ch: string): boolean {
  return isAsciiDigit(ch) || isAsciiAlpha(ch);
}

function isHostChar(ch: string): boolean {
  return isAsciiAlphaNum(ch) || ch === '-' || ch === '.';
}

function isUrlBodyChar(ch: string): boolean {
  const code = ch.charCodeAt(0);
  if (code <= 0x20 || code >= 0x7f) return false;
  switch (ch) {
    case '<':
    case '>':
    case '"':
    case '`':
    case '{':
    case '}':
    case '|':
    case '\\':
    case '^':
      return false;
    default:
      return true;
  }
}

function countChar(s: string, target: string): number {
  let count = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === target) count++;
  }
  return count;
}

function trimTrailingUrlPunctuation(raw: string, minLen: number): string {
  let end = raw.length;
  while (end > minLen) {
    const last = raw[end - 1]!;
    if (
      last === '.' ||
      last === ',' ||
      last === ';' ||
      last === ':' ||
      last === '!' ||
      last === '?' ||
      last === "'" ||
      last === '"' ||
      last === '~'
    ) {
      end--;
      continue;
    }
    const slice = raw.slice(0, end);
    if (last === ')' && countChar(slice, ')') > countChar(slice, '(')) {
      end--;
      continue;
    }
    if (last === ']' && countChar(slice, ']') > countChar(slice, '[')) {
      end--;
      continue;
    }
    if (last === '}' && countChar(slice, '}') > countChar(slice, '{')) {
      end--;
      continue;
    }
    break;
  }
  return raw.slice(0, end);
}

function tryParseValidatedHttpUrl(candidate: string): string | null {
  try {
    const parsed = new URL(candidate);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return null;
    }
    const host = parsed.hostname;
    if (!host) return null;
    if (host !== 'localhost' && !host.includes('.') && !host.includes(':')) {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

function matchSchemeUrl(text: string, start: number): { text: string; href: string } | null {
  if (start > 0 && isAsciiAlphaNum(text[start - 1]!)) {
    return null;
  }
  const head8 = text.slice(start, start + 8).toLowerCase();
  let schemeLen = 0;
  if (head8 === 'https://') {
    schemeLen = 8;
  } else if (head8.startsWith('http://')) {
    schemeLen = 7;
  } else {
    return null;
  }

  let end = start + schemeLen;
  while (end < text.length && isUrlBodyChar(text[end]!)) {
    end++;
  }
  const candidate = trimTrailingUrlPunctuation(text.slice(start, end), schemeLen);
  if (candidate.length <= schemeLen) return null;

  const href = tryParseValidatedHttpUrl(candidate);
  if (!href) return null;
  return { text: candidate, href };
}

function isAllDigits(s: string): boolean {
  if (s.length === 0) return false;
  for (let i = 0; i < s.length; i++) {
    if (!isAsciiDigit(s[i]!)) return false;
  }
  return true;
}

function isValidDomainLabels(labels: string[]): boolean {
  if (labels.length < 2) return false;
  for (const label of labels) {
    if (label.length === 0) return false;
    if (label.startsWith('-') || label.endsWith('-')) return false;
  }
  const tld = labels[labels.length - 1]!;
  if (tld.length < 2) return false;
  for (let i = 0; i < tld.length; i++) {
    if (!isAsciiAlpha(tld[i]!)) return false;
  }
  return true;
}

function matchSchemelessUrl(text: string, start: number): { text: string; href: string } | null {
  if (start > 0) {
    const prev = text[start - 1]!;
    if (isAsciiAlphaNum(prev) || prev === '.' || prev === '/' || prev === '@' || prev === '_' || prev === '-') {
      return null;
    }
  }
  if (!isAsciiAlphaNum(text[start]!)) {
    return null;
  }

  let hostEnd = start;
  while (hostEnd < text.length && isHostChar(text[hostEnd]!)) {
    hostEnd++;
  }
  while (hostEnd > start && text[hostEnd - 1] === '.') {
    hostEnd--;
  }
  const host = text.slice(start, hostEnd);
  if (!host.includes('.')) return null;

  const labels = host.split('.');
  if (!isValidDomainLabels(labels)) return null;

  const firstLower = labels[0]!.toLowerCase();
  const tldLower = labels[labels.length - 1]!.toLowerCase();
  const isWww = firstLower === 'www';

  let cursor = hostEnd;
  // Optional :port
  if (cursor < text.length && text[cursor] === ':') {
    let portEnd = cursor + 1;
    while (portEnd < text.length && isAsciiDigit(text[portEnd]!)) {
      portEnd++;
    }
    if (portEnd > cursor + 1) {
      const portNum = Number(text.slice(cursor + 1, portEnd));
      if (portNum >= 1 && portNum <= 65535) {
        cursor = portEnd;
      }
    }
  }

  const next = cursor < text.length ? text[cursor]! : '';
  // Reject email-like or identifier-like continuations such as host@foo or host_bar
  if (next === '@' || next === '_' || isAsciiAlphaNum(next)) {
    return null;
  }

  const hasPathOrQuery = next === '/' || next === '?' || next === '#';
  if (hasPathOrQuery) {
    while (cursor < text.length && isUrlBodyChar(text[cursor]!)) {
      cursor++;
    }
  }

  const candidate = trimTrailingUrlPunctuation(text.slice(start, cursor), host.length);
  const effectiveHasPath = candidate.length > host.length && (
    candidate[host.length] === '/' ||
    candidate[host.length] === '?' ||
    candidate[host.length] === '#'
  );

  if (!isWww) {
    const sldIsNumeric = labels.length === 2 && isAllDigits(labels[0]!);
    if (sldIsNumeric) {
      if (!NUMERIC_SLD_TLDS.has(tldLower)) return null;
    } else if (ALWAYS_ALLOWED_TLDS.has(tldLower)) {
      // ok
    } else if (PATH_REQUIRED_TLDS.has(tldLower)) {
      if (!effectiveHasPath) return null;
    } else {
      return null;
    }
  }

  const href = tryParseValidatedHttpUrl(`https://${candidate}`);
  if (!href) return null;
  return { text: candidate, href };
}

function matchNumber(text: string, start: number): string | null {
  if (!isAsciiDigit(text[start]!)) return null;
  let end = start;
  while (end < text.length && isAsciiDigit(text[end]!)) {
    end++;
  }

  // Merge a single decimal fractional part (e.g. 128.50) when not part of an IP/date like 2026.12.14
  const precededByDotDigit = start >= 2 && text[start - 1] === '.' && isAsciiDigit(text[start - 2]!);
  if (
    !precededByDotDigit &&
    end + 1 < text.length &&
    text[end] === '.' &&
    isAsciiDigit(text[end + 1]!)
  ) {
    let fracEnd = end + 1;
    while (fracEnd < text.length && isAsciiDigit(text[fracEnd]!)) {
      fracEnd++;
    }
    const followedByDotDigit =
      fracEnd + 1 < text.length && text[fracEnd] === '.' && isAsciiDigit(text[fracEnd + 1]!);
    if (!followedByDotDigit) {
      end = fracEnd;
    }
  }

  return text.slice(start, end);
}

/**
 * Tokenize SMS content into plain text, clickable URLs, and copyable numbers without regex.
 */
export function tokenizeSmsContent(text: string): SmsSegmentToken[] {
  if (!text) return [];
  const tokens: SmsSegmentToken[] = [];
  let textStart = 0;
  let i = 0;

  const flushText = (end: number) => {
    if (end > textStart) {
      tokens.push({ type: 'text', text: text.slice(textStart, end) });
    }
  };

  while (i < text.length) {
    const schemeUrl = matchSchemeUrl(text, i);
    if (schemeUrl) {
      flushText(i);
      tokens.push({ type: 'url', text: schemeUrl.text, href: schemeUrl.href });
      i += schemeUrl.text.length;
      textStart = i;
      continue;
    }

    const schemelessUrl = matchSchemelessUrl(text, i);
    if (schemelessUrl) {
      flushText(i);
      tokens.push({ type: 'url', text: schemelessUrl.text, href: schemelessUrl.href });
      i += schemelessUrl.text.length;
      textStart = i;
      continue;
    }

    const num = matchNumber(text, i);
    if (num) {
      flushText(i);
      tokens.push({ type: 'number', text: num });
      i += num.length;
      textStart = i;
      continue;
    }

    i++;
  }

  flushText(text.length);
  return tokens;
}

export function countSmsSegments(text: string): {
  chars: number;
  segments: number;
  encoding: 'GSM' | 'UCS2';
} {
  const chars = text.length;
  let isAscii = true;
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) > 0x7f) {
      isAscii = false;
      break;
    }
  }
  const encoding = isAscii ? 'GSM' : 'UCS2';
  if (chars === 0) {
    return { chars: 0, segments: 1, encoding };
  }
  const singleMax = isAscii ? 160 : 70;
  const multiMax = isAscii ? 153 : 67;
  const segments = chars <= singleMax ? 1 : Math.ceil(chars / multiMax);
  return { chars, segments, encoding };
}

/**
 * Tokenize positive search terms (excluding -negated terms) matching backend parser.
 */
export function parseHighlightTerms(raw: string): string[] {
  const s = raw.trim();
  if (!s) return [];
  const terms: string[] = [];
  let i = 0;

  while (i < s.length) {
    while (i < s.length && (s[i] === ' ' || s[i] === '\t' || s[i] === '\n' || s[i] === '\r')) {
      i++;
    }
    if (i >= s.length) break;

    let excluded = false;
    if (s[i] === '-' && i + 1 < s.length && s[i + 1] !== ' ' && s[i + 1] !== '\t') {
      excluded = true;
      i++;
    }

    let token = '';
    if (s[i] === '"') {
      i++;
      const start = i;
      while (i < s.length && s[i] !== '"') i++;
      token = s.slice(start, i);
      if (i < s.length && s[i] === '"') i++;
    } else {
      const start = i;
      while (i < s.length && s[i] !== ' ' && s[i] !== '\t' && s[i] !== '\n' && s[i] !== '\r') {
        i++;
      }
      token = s.slice(start, i);
    }

    token = token.trim();
    if (!excluded && token.length > 0) {
      terms.push(token);
    }
  }
  return terms;
}

function normalizeTerms(terms: string[]): string[] {
  return Array.from(new Set(terms.map((t) => t.toLowerCase()).filter((t) => t.length > 0)));
}

function appendHighlightedFragment(parent: Node, text: string, uniqueTerms: string[]): void {
  if (uniqueTerms.length === 0 || text.length === 0) {
    parent.appendChild(document.createTextNode(text));
    return;
  }

  const lower = text.toLowerCase();
  let cursor = 0;

  while (cursor < text.length) {
    let matchIdx = -1;
    let matchLen = 0;

    for (const term of uniqueTerms) {
      const idx = lower.indexOf(term, cursor);
      if (idx !== -1 && (matchIdx === -1 || idx < matchIdx || (idx === matchIdx && term.length > matchLen))) {
        matchIdx = idx;
        matchLen = term.length;
      }
    }

    if (matchIdx === -1) {
      parent.appendChild(document.createTextNode(text.slice(cursor)));
      break;
    }

    if (matchIdx > cursor) {
      parent.appendChild(document.createTextNode(text.slice(cursor, matchIdx)));
    }
    const mark = document.createElement('mark');
    mark.textContent = text.slice(matchIdx, matchIdx + matchLen);
    parent.appendChild(mark);
    cursor = matchIdx + matchLen;
  }
}

/**
 * Render plain text with case-insensitive term highlighting using safe DOM nodes only.
 */
export function renderHighlightedText(container: HTMLElement, text: string, terms: string[]): void {
  const unique = normalizeTerms(terms);
  if (unique.length === 0 || text.length === 0) {
    container.replaceChildren(text);
    return;
  }
  const frag = document.createDocumentFragment();
  appendHighlightedFragment(frag, text, unique);
  container.replaceChildren(frag);
}

const copiedFeedbackTimers = new WeakMap<HTMLButtonElement, number>();

function markNumberCopied(btn: HTMLButtonElement): void {
  const prevTimer = copiedFeedbackTimers.get(btn);
  if (prevTimer !== undefined) {
    window.clearTimeout(prevTimer);
  }
  btn.dataset.copied = 'true';
  const timer = window.setTimeout(() => {
    delete btn.dataset.copied;
    copiedFeedbackTimers.delete(btn);
  }, 1500);
  copiedFeedbackTimers.set(btn, timer);
}

export interface RenderSmsContentOptions {
  terms?: string[];
  onCopyNumber: (num: string) => void;
}

/**
 * Render SMS body with highlighted clickable URLs, click-to-copy numbers, and optional search highlights.
 */
export function renderSmsContent(
  container: HTMLElement,
  text: string,
  options: RenderSmsContentOptions,
): void {
  if (!text) {
    container.replaceChildren();
    return;
  }

  const uniqueTerms = normalizeTerms(options.terms ?? []);
  const tokens = tokenizeSmsContent(text);
  const frag = document.createDocumentFragment();

  for (const tok of tokens) {
    if (tok.type === 'text') {
      appendHighlightedFragment(frag, tok.text, uniqueTerms);
    } else if (tok.type === 'url') {
      const link = document.createElement('a');
      link.className = 'sms-link';
      link.href = tok.href;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.title = `打开链接: ${tok.href}`;
      appendHighlightedFragment(link, tok.text, uniqueTerms);
      frag.appendChild(link);
    } else {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'sms-num';
      btn.setAttribute('aria-label', `复制数字 ${tok.text}`);
      btn.title = `点击复制 ${tok.text}`;
      appendHighlightedFragment(btn, tok.text, uniqueTerms);
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        markNumberCopied(btn);
        options.onCopyNumber(tok.text);
      });
      frag.appendChild(btn);
    }
  }

  container.replaceChildren(frag);
}

const fullDateFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
});

const shortDateFormatter = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
});

const timeOnlyFormatter = new Intl.DateTimeFormat('zh-CN', {
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
});

export function formatFullTime(unixSec: number): string {
  if (!unixSec) return '—';
  return fullDateFormatter.format(new Date(unixSec * 1000));
}

export function formatCompactTime(unixSec: number): string {
  if (!unixSec) return '—';
  const date = new Date(unixSec * 1000);
  const now = new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  if (sameDay) {
    return timeOnlyFormatter.format(date);
  }
  if (date.getFullYear() === now.getFullYear()) {
    return shortDateFormatter.format(date);
  }
  return fullDateFormatter.format(date);
}
