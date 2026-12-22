import { Runners } from "../components/runners";

export function RunnersPage({ desktopRunnerId }: { desktopRunnerId?: string }) {
  return <Runners desktopRunnerId={desktopRunnerId} />;
}
