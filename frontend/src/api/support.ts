import { get, post, put } from '@/utils/request'

export interface Channel { id: string; name: string; bot_identity: string; agent_id?: string; enabled: boolean }
export interface Staff { staff_id: string; name: string; enabled: boolean }
export interface Group {
  chat_id: string
  name: string
  enabled: boolean
  default_products: string[]
  staff_ids: string[]
  footer?: string
}
export interface Shift { product_id: string; date: string; staff_id: string }

export interface Roster {
  revision: number
  channels: Channel[]
  channel_id: string
  groups: Group[]
  staff: Staff[]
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

export interface PublicationStatus {
  enabled: boolean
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

export async function saveRoster({ channel_id, revision, groups, shifts, staff }: Roster) {
  return read(await put<Response<Roster>>(`${api}/roster`, { channel_id, revision, groups, shifts, staff }))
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
