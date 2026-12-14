export type Direction = 0 | 1; // 0 = receive, 1 = send

export interface SMS {
  id: number;
  direction: Direction;
  time: number; // UTC unix seconds
  peer: string;
  content: string;
}

export interface QueryResult {
  items: SMS[];
  total: number;
  limit: number;
  offset: number;
}

export interface ConversationSummary {
  peer: string;
  last_id: number;
  last_direction: Direction;
  last_time: number;
  last_content: string;
  total_count: number;
  receive_count: number;
  send_count: number;
}

export interface DeviceStatus {
  online: boolean;
  clients: string[];
  last_seen: number;
}

export interface StatsData {
  total: number;
  received: number;
  sent: number;
  peers: number;
}

export interface StatsResponse {
  stats: StatsData;
  device: DeviceStatus;
}

export interface SendResponse {
  req_id: number;
  status: string;
}

export interface SendResultEvent {
  req_id: number;
  ok: boolean;
  error?: string;
}

export interface SMSCreatedEvent {
  sms: SMS;
  req_id: number;
}

export interface SMSDeletedEvent {
  ids: number[];
  deleted: number;
}

export type SortField = 'time' | 'id' | 'peer' | 'length';
export type SortOrder = 'asc' | 'desc';
export type SearchScope = 'all' | 'content' | 'peer';
export type DirectionFilter = 'all' | 'receive' | 'send';

export interface FilterState {
  q: string;
  exclude: string;
  scope: SearchScope;
  direction: DirectionFilter;
  peer: string;
  peerExact: boolean;
  from: number | null;
  to: number | null;
  quickRange: 'all' | 'today' | '7d' | '30d' | 'custom';
  sort: SortField;
  order: SortOrder;
  limit: number;
  offset: number;
}
