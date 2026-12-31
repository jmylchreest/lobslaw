import { date } from "../../hearth/model";
import { clock } from "../../hearth/presentation";

export const written = (value: string) => new Date(value).toDateString() === new Date().toDateString() ? `today at ${clock(Date.parse(value))}` : date(value);
