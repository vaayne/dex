import { createContext } from "react";

export interface GenUIActionContextValue {
  interactive: boolean;
  onReply?: (text: string) => Promise<void> | void;
}

export const GenUIActionContext = createContext<GenUIActionContextValue>({
  interactive: false,
});
