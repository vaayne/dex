declare module "@novnc/novnc" {
  export interface RFBOptions {
    wsProtocols?: string[];
    credentials?: { password?: string };
  }

  export default class RFB {
    constructor(target: HTMLElement, url: string, options?: RFBOptions);
    scaleViewport: boolean;
    viewOnly: boolean;
    addEventListener(
      type: string,
      listener: (event: { detail: { clean?: boolean; status?: string } }) => void,
    ): void;
    disconnect(): void;
  }
}
