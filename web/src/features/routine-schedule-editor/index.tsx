import { RoutineEditor } from "../../components/RoutineEditor";
import "./routine-schedule-editor.css";

export function RoutineScheduleEditor(props: Parameters<typeof RoutineEditor>[0]) {
  return <div className="hb-routine-editor"><RoutineEditor {...props} /></div>;
}
