declare module "@novnc/novnc" {
  export interface RFBCredentials {
    username?: string;
    password?: string;
    target?: string;
  }

  export interface RFBOptions {
    wsProtocols?: string[];
    credentials?: RFBCredentials;
  }

  export interface RFBEventDetail {
    clean?: boolean;
    status?: string;
    types?: string[];
  }

  export default class RFB {
    constructor(target: HTMLElement, urlOrSocket: string | WebSocket, options?: RFBOptions);
    scaleViewport: boolean;
    viewOnly: boolean;
    addEventListener(type: string, listener: (event: { detail: RFBEventDetail }) => void): void;
    sendCredentials(credentials: RFBCredentials): void;
    disconnect(): void;
  }
}
