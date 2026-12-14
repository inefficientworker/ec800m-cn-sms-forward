import type {
  ConversationSummary,
  DirectionFilter,
  FilterState,
  QueryResult,
  SendResponse,
  StatsResponse,
} from './types.ts';

async function requestJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'same-origin',
    ...init,
    headers: {
      Accept: 'application/json',
      ...(init?.headers ?? {}),
    },
  });

  if (!res.ok) {
    let msg = `请求失败 (${res.status})`;
    try {
      const body = (await res.json()) as { error?: string };
      if (body.error) {
        msg = body.error;
      }
    } catch {
      // ignore non-json error body
    }
    throw new Error(msg);
  }
  return (await res.json()) as T;
}

export function buildQueryParams(state: FilterState, includePagination = true): URLSearchParams {
  const params = new URLSearchParams();
  if (state.q.trim()) params.set('q', state.q.trim());
  if (state.exclude.trim()) params.set('exclude', state.exclude.trim());
  if (state.scope !== 'all') params.set('scope', state.scope);
  if (state.direction !== 'all') params.set('direction', state.direction);
  if (state.peer.trim()) params.set('peer', state.peer.trim());
  if (state.peerExact && state.peer.trim()) params.set('peer_exact', '1');
  if (state.from !== null) params.set('from', String(state.from));
  if (state.to !== null) params.set('to', String(state.to));
  params.set('sort', state.sort);
  params.set('order', state.order);
  if (includePagination) {
    params.set('limit', String(state.limit));
    params.set('offset', String(state.offset));
  }
  return params;
}

export function fetchSMS(state: FilterState): Promise<QueryResult> {
  const params = buildQueryParams(state, true);
  return requestJSON<QueryResult>(`/api/sms?${params.toString()}`);
}

export function fetchPeerMessages(peer: string, limit = 50, offset = 0): Promise<QueryResult> {
  const params = new URLSearchParams({
    peer,
    peer_exact: '1',
    sort: 'time',
    order: 'desc',
    limit: String(limit),
    offset: String(offset),
  });
  return requestJSON<QueryResult>(`/api/sms?${params.toString()}`);
}

export async function fetchConversations(
  q: string,
  direction: DirectionFilter,
): Promise<ConversationSummary[]> {
  const params = new URLSearchParams();
  if (q.trim()) params.set('q', q.trim());
  if (direction !== 'all') params.set('direction', direction);
  const res = await requestJSON<{ items: ConversationSummary[] }>(
    `/api/conversations?${params.toString()}`,
  );
  return res.items;
}

export function fetchStats(): Promise<StatsResponse> {
  return requestJSON<StatsResponse>('/api/stats');
}

export function sendSMS(peer: string, content: string): Promise<SendResponse> {
  return requestJSON<SendResponse>('/api/sms/send', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ peer, content }),
  });
}

export function deleteSMSBatch(ids: number[]): Promise<{ deleted: number }> {
  return requestJSON<{ deleted: number }>('/api/sms/delete', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ids }),
  });
}

export function buildExportUrl(state: FilterState, format: 'csv' | 'json'): string {
  const params = buildQueryParams(state, false);
  params.set('format', format);
  return `/api/export?${params.toString()}`;
}
