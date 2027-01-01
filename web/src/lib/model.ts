import { request } from "../api";

export interface JobInput { title:string; outcome:string; bot:string; team:string; context:string; formats:string[] }
/** A message the person sent a job's hob about the job: the chat-turn ID, the server's turn ID and when. */
export interface JobReply { id:string; turn:string; at:string }
export interface Job extends JobInput { id:string; created:string; ended?:string; state:string; task?:string; error?:string; origin?:string; delivery?:string; artifact?:string; replies?:JobReply[]; number?:number; request?:string }
export interface Delivery { id:string; title:string; kind:string; text:string; bot:string; team:string; date:string; artifact?:string; version?:number; job?:string; turn?:string; task?:string; read:boolean; archived:boolean }
export interface FileInfo { name:string; format:string; size:number }
export interface Version { number:number; text:string; date:string; job:string; base?:number; files:FileInfo[] }
export interface Artifact { id:string; title:string; bot:string; team:string; approved?:number; versions:Version[]; shares?:Record<string,number> }
/** All that someone given access may read of a report. */
export interface SharedArtifact { id:string; title:string; versions:Pick<Version,"number"|"text"|"files">[] }
export type Cadence = "quick" | "daily" | "weekdays" | "weekly" | "once" | "custom";
export interface Routine extends JobInput { id:string; request?:string; cadence:Cadence; time:string; timezone:string; date?:string; days?:number[]; paused:boolean; next:string; last?:string; status?:string; completed?:string; history?: RoutineOccurrence[] }
export interface RoutineOccurrence { at:string; outcome:string; manual?:boolean; job?:string; inbox?:string; task?:string; execution?:string; approval?:string; delivery?:string }
export interface RoutineHistory { id:string; source:"hearth"|"bot"|"commitment"; owner:string; bot:string; team?:string; title:string; timezone:string; schedule:string; nextRun?:string; paused:boolean; history:RoutineOccurrence[] }
export interface SchedulePreview extends Routine { runs:string[] }
// The server rejects date on any cadence but once and days on any but custom.
type ScheduleTiming =
  | { cadence:"once"; date:string; days?:never }
  | { cadence:"custom"; days:number[]; date?:never }
  | { cadence:Exclude<Cadence,"once"|"custom">; date?:never; days?:never };
export type ScheduleRequest = JobInput & { time:string; timezone:string } & ScheduleTiming;
export interface Progress { task?:string; turn?:string; job?:string; bot:string; team:string; step:string; percent?:number; updated:string }
// Hobs are not searched server-side; the command bar matches them from the bot list.
export type SearchKind = "artifact" | "delivery" | "job" | "schedule";
export interface SearchResult { type:SearchKind; id:string; title:string; snippet:string; link:string; bot:string; date:string }
export interface SearchResponse { query:string; results:SearchResult[]; truncated:boolean }
export interface Monitor { id:string; request?:string; name:string; bot:string; team:string; url:string; header:string; protocol?:string; readAction?:string; fixAction?:string; investigation?:string; field:string; match:string; fixUrl:string; fixBody:string; interval:number; paused:boolean; next:string; last:string; status:string; history?:{at:string;status:string}[] }
/** Why a daily agenda is empty or incomplete (calendar.AgendaReason in internal/google/calendar/daily_agenda.go). */
export type AgendaReason = "not_configured" | "no_calendars" | "partial";
export interface DailyEvent { title:string; start:string; allDay:boolean; calendar:string; link?:string }
export interface DailyAgenda { events:DailyEvent[]; complete:boolean; warning?:string; reason?:AgendaReason; timezone:string }
export interface Prefs { sound:boolean; quietStart:string; quietEnd:string; timezone:string; checksPaused:boolean }
export interface Snapshot { jobs:Job[]|null; artifacts:Artifact[]|null; deliveries:Delivery[]|null; schedules:Routine[]|null; monitors:Monitor[]|null; notes:Record<string,string>|null; prefs:Prefs; last:string; demo:boolean; chatExample?:string; chatStarted?:boolean; hosts?:string[]; canSaveSkill?:boolean; savesOnce?:boolean; followsOnce?:boolean; checksNotes?:boolean; revision?:string; progress?:Progress[]; now:string }

export const hearthApi = {
  get: <T>(path = "", signal?: AbortSignal) => request<T>(`/v1/hearth${path ? `/${path}` : ""}`, { signal }),
  post: <T>(path:string, value:unknown, signal?: AbortSignal) => request<T>(`/v1/hearth/${path}`,{method:"POST",body:JSON.stringify(value),signal}),
};
export const previewSchedule = (input:ScheduleRequest) => hearthApi.post<SchedulePreview>("preview-schedule", input);
export const searchWorkspace = (q:string, signal?:AbortSignal) => hearthApi.get<SearchResponse>(`search?${new URLSearchParams({ q })}`, signal);
export function reportChatPath(artifact: Pick<Artifact,"id"|"bot">, version: number) {
  return `/bots/${encodeURIComponent(artifact.bot)}?${new URLSearchParams({ report: artifact.id, version: String(version) })}`;
}
export const fileHref = (artifact: string, version: number, format: string, shared = false) =>
  `/v1/hearth/${shared ? "shared" : "artifacts"}/${encodeURIComponent(artifact)}/${version}/${encodeURIComponent(format)}`;
export const labels: Record<string,string> = {queued:"Queued",admitted:"Queued",working:"Working",waiting:"Needs you",delivered:"Delivered",failed:"Failed",cancelled:"Stopped",denied:"Denied",uncertain:"Outcome uncertain"};
export function date(value?:string, timeZone?:string) { return value && !value.startsWith("0001") ? new Date(value).toLocaleString([], {timeZone,month:"short",day:"numeric",hour:"numeric",minute:"2-digit"}) : "—"; }
export function id() { return Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2,"0")).join(""); }
export function inQuietHours(p:Prefs) {
  if (!p.quietStart || !p.quietEnd) return false;
  const clock = new Intl.DateTimeFormat("en-GB",{timeZone:p.timezone||"UTC",hour:"2-digit",minute:"2-digit",hourCycle:"h23"}).format(new Date());
  return p.quietStart<p.quietEnd ? clock>=p.quietStart && clock<p.quietEnd : clock>=p.quietStart || clock<p.quietEnd;
}
