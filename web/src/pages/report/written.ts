import { date } from "../../lib/model";
import { clock } from "../../lib/presentation";

export const written = (value: string) => new Date(value).toDateString() === new Date().toDateString() ? `today at ${clock(Date.parse(value))}` : date(value);
