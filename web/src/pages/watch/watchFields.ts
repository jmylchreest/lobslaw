export interface WatchFields {
  name: string; bot: string; url: string; header: string; protocol: string; readAction: string; fixAction: string;
  investigation: string; identifier: string; field: string; match: string; key: string; fixUrl: string; fixBody: string;
  interval: number; consent: boolean; fix: boolean;
}

export const blankWatch: WatchFields = {
  name: "", bot: "", url: "", header: "Authorization", protocol: "", readAction: "", fixAction: "", investigation: "",
  identifier: "", field: "status", match: "", key: "", fixUrl: "", fixBody: "{}", interval: 15, consent: false, fix: false,
};

export const sampleWatch: Partial<WatchFields> = {
  name: "Provisioning watch", url: "sample://status", field: "status", match: "failure", fixUrl: "sample://reset", fixBody: "{}",
};

/** The body for monitors and test-monitor; a fix goes only when asked for. */
export function watchRequest({ fix, ...fields }: WatchFields, team = "") {
  return { ...fields, team, fixUrl: fix ? fields.fixUrl : "", fixBody: fix ? fields.fixBody : "" };
}

/** What a test read means. The server acts at once on a value already waited for. */
export function testSentence(value: string, match: string, who: string) {
  const now = `Tried just now. It says “${value}”`;
  return match && value === match ? `${now}, which you're waiting for, so ${who} would act at the first check.` : `${now}, so ${who} would stay quiet for now.`;
}
