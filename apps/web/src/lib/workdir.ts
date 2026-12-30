import type { Session } from "../api/generated/types.gen";

type Location = Pick<Session, "projectWorkdir" | "runnerId" | "cwd">;

export function effectiveSessionRunner(session: Location) {
  return session.runnerId || (session.cwd ? "local" : session.projectWorkdir?.runnerId) || "local";
}

export function effectiveSessionCwd(session: Location) {
  return session.cwd || (session.runnerId ? "" : (session.projectWorkdir?.path ?? ""));
}
