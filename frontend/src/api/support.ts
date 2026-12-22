import { get, getDown, post, put } from '@/utils/request'

export interface Channel { id: string; name: string; bot_identity: string; agent_id?: string; enabled: boolean }
export interface Staff { staff_id: string; name: string; enabled: boolean }
export interface Group {
  chat_id: string
  name: string
  enabled: boolean
  default_products: string[]
  staff_ids: string[]
  collaborator_ids?: string[]
  footer?: string
}
export interface Shift { product_id: string; date: string; staff_id: string }

export interface Roster {
  revision: number
  channels: Channel[]
  channel_id: string
  groups: Group[]
  staff: Staff[] // Read-only snapshot of people referenced by the saved configuration.
  shifts: Shift[]
}

type Response<T> = { success: boolean; data: T; message?: string }
const api = '/api/v1/support'

function read<T>(response: Response<T>): T {
  if (!response.success) throw new Error(response.message)
  return response.data
}

export async function getRoster(channel?: string) {
  return read(await get<Response<Roster>>(`${api}/roster`, { params: { channel_id: channel } }))
}

export interface PublicationLoad {
  loaded_at: string
  connection_epoch: number
  publication: string
  documents: number
  model: string
  guidance: string
  bridge: string
  snapshot?: string
  direct_images: boolean
  // For each earlier record the server compares it with the latest load.
  changes?: {
    added: number
    removed: number
    originals: number
    scopes: number
    reviews: number
    references_changed: boolean
    skills_changed: boolean
  }
}

export interface PublicationStatus {
  enabled: boolean
  history?: {
    state: 'ready' | 'empty' | 'unavailable'
    current?: boolean
    loads: PublicationLoad[]
  }
  git_sync?: {
    product_id: string
    state: 'unbound' | 'unknown' | 'unavailable' | 'started' | 'ready' | 'failed'
    attempted_at?: string
    last_success_at?: string
    last_success_commit?: string
    stage?: 'list_source_modules' | 'fetch_knowledge' | 'fetch_sources' | 'publish_full'
    reason?: 'connect_timeout' | 'process_timeout' | 'host_key' | 'permission' | 'git_error' | 'invalid' | 'failed'
  }
  git_release?: {
    state: 'following' | 'pinned' | 'unavailable'
    commit?: string
    recorded_at?: string
    revision?: number
  }
  publication?: {
    group: string
    version: string
    git: { documents: number; published_documents: number; references: number; guide: string; skills: string[] }
  }
  snapshot: {
    state: 'unbound' | 'unavailable' | 'ready' | 'failed'
    version?: string
    loaded_version?: string
    needs_reload: boolean
    last_success_at?: string
    loaded_at?: string
    attempted_at?: string
    missing_mirrors?: number
    error_source?: 'client' | 'scope' | 'client_sources' | 'gateway_sources' | 'storage'
  }
}

export async function getPublicationStatus(channel: string) {
  // A cold publication verifies every approved chunk before caching the result.
  return read(await get<Response<PublicationStatus>>(`${api}/publication`, { params: { channel_id: channel }, timeout: 90_000 }))
}

export async function saveRoster({ channel_id, revision, groups, shifts }: Roster) {
  return read(await put<Response<Roster>>(`${api}/roster`, { channel_id, revision, groups, shifts }))
}

export interface DirectoryPerson { staff_id: string; name: string; departments: string[]; title?: string }
export interface DirectorySyncStatus {
  status: 'never' | 'ready' | 'permission_denied' | 'scope_unavailable' | 'unavailable'
  attempted_ms: number
  synced_ms: number
}
export interface DirectorySync {
  state: 'queued' | 'running' | 'idle' | 'disabled'
  finished_ms: number
  next_check_ms: number
  organization: DirectorySyncStatus & { people: DirectoryPerson[] | null; full_scope: boolean }
}
export async function getDirectory(channel: string) {
  return read(await get<Response<DirectorySync>>(`${api}/directory`, { params: { channel_id: channel } }))
}
export async function requestDirectorySync(channel: string) {
  return read(await post<Response<DirectorySync>>(`${api}/directory/sync?channel_id=${encodeURIComponent(channel)}`, {}))
}

export interface Delivery {
  id: string
  turn_id: string
  chat_id: string
  kind: 'escalation' | 'reply' | 'registration'
  product_id: string
  event_id: string
  date: string
  status: string
  late_status?: '' | 'sent' | 'failed'
  attempt_no: number
  created_ms: number
  reason: string
  staff_ids: string[]
  confirmed: number
  cancelled: number
  can_retry: boolean
  can_reopen: boolean
  decision_revision: number
  can_reconcile: boolean
  can_resolve: boolean
  resolved_at: number
}

export interface Decision {
  channel_id: string
  attempt_no: number
  action: 'retry' | 'sent' | 'failed' | 'resolve' | 'reopen'
  decision_revision?: number
  refresh_roster?: true
  reason: string
}

export async function listDeliveries(channel: string) {
  const rows = read(await get<Response<Delivery[]>>(`${api}/deliveries`, { params: { channel_id: channel } }))
  return rows ?? []
}

export async function deliveryAction(id: string, body: Decision) {
  read(await post<Response<unknown>>(`${api}/deliveries/${encodeURIComponent(id)}/action`, body))
}

export interface SupportTicket {
  id: string
  user_id: string
  chat_id: string
  sender_name: string
  sender_departments?: string[]
  group_name: string
  question: string
  available: boolean
  created_ms: number
  updated_ms: number
  turn_count: number
  transfer_count: number
  transfer_status: 'none' | 'pending' | 'sent' | 'resolved' | 'attention'
  delivery_attention?: boolean
  product_ids: string[]
  search_hits?: TicketSearchHit[]
  search_hit_count?: number
  resolved_ms: number
  resolved_by: string
}

export interface TicketSearchHit {
  turn_id: string
  kind: 'question' | 'reply' | 'group_reply'
  task_id?: string
  attempt_no?: number
  source_message_id?: string
  excerpt: string
}

export interface TicketReply {
  task_id: string
  kind: string
  attempt_no: number
  status: string
  late_status: string
  handed_ms: number
  finished_ms: number
  text: string
  available: boolean
  images?: number[]
  provenance?: {
    publication: string
    snapshot?: string
    guidance: string
    runtime_called: boolean
    runtime_failed?: boolean
    model?: string
    sources?: string[]
  }
}

export interface TicketTurn {
  id: string
  created_ms: number
  status: string
  failure_code: string
  sender_name: string
  sender_departments?: string[]
  group_name: string
  text: string
  image_count: number
  available: boolean
  images: number[]
  replies: TicketReply[]
  related_messages?: { source_message_id: string; sender_name: string; text: string; created_ms: number }[]
}

export interface TicketTransfer {
  id: string
  turn_id: string
  product_id: string
  status: string
  reason: string
  resolved_ms: number
  staff_ids: string[] | null
  created_ms: number
  attempt_no: number
}

export interface TicketDetail extends SupportTicket {
  turns: TicketTurn[]
  transfers: TicketTransfer[]
  deliveries?: Delivery[]
}

export interface TicketOption { id: string; name: string; departments?: string[] }
export interface TicketOptions { senders: TicketOption[]; departments: TicketOption[]; groups: TicketOption[]; products: TicketOption[] }
export interface TicketFilters {
  q?: string
  user_id?: string
  department?: string
  chat_id?: string
  product_id?: string
  start_date?: string
  end_date?: string
  transfer_status?: string
  delivery_status?: string
  resolution_status?: string
}
export interface TicketPage { items: SupportTicket[]; total: number; page_size: number; options: TicketOptions }

export async function listTickets(channel: string, page: number, filters: TicketFilters = {}) {
  return read(await get<Response<TicketPage>>(`${api}/tickets`, { params: { channel_id: channel, page, ...filters } }))
}

export async function getTicket(channel: string, id: string) {
  return read(await get<Response<TicketDetail>>(`${api}/tickets/${encodeURIComponent(id)}`, { params: { channel_id: channel } }))
}

export async function setTicketResolution(channel: string, id: string, resolved: boolean) {
  return read(await post<Response<unknown>>(`${api}/tickets/${encodeURIComponent(id)}/resolution?channel_id=${encodeURIComponent(channel)}`, { resolved }))
}

export function getTicketImage(channel: string, id: string, turn: string, number: number) {
  return getDown(`${api}/tickets/${encodeURIComponent(id)}/turns/${encodeURIComponent(turn)}/images/${number}?channel_id=${encodeURIComponent(channel)}`)
}

export function getTicketReplyImage(channel: string, id: string, turn: string, task: string, attempt: number, number: number) {
  return getDown(`${api}/tickets/${encodeURIComponent(id)}/turns/${encodeURIComponent(turn)}/replies/${encodeURIComponent(task)}/${attempt}/images/${number}?channel_id=${encodeURIComponent(channel)}`)
}
