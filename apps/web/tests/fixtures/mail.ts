import { execFileSync } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer as createTlsServer, type Server as TlsServer, type TLSSocket } from "node:tls";
import { defineService } from "e2e";

export type CapturedMail = { from: string; to: string[]; data: string };

export type MailService = {
  readonly host: string;
  readonly caPath: string;
  readonly imapPort: number;
  readonly smtpPort: number;
  readonly received: () => CapturedMail[];
};

const host = "mail.example.test";
const password = "synthetic-mail-password";

function writeCertificate(dir: string) {
  const keyPath = join(dir, "key.pem");
  const certPath = join(dir, "cert.pem");

  execFileSync(
    "openssl",
    [
      "req",
      "-x509",
      "-newkey",
      "rsa:2048",
      "-nodes",
      "-days",
      "1",
      "-subj",
      `/CN=${host}`,
      "-addext",
      `subjectAltName=DNS:${host}`,
      "-addext",
      "basicConstraints=critical,CA:TRUE",
      "-addext",
      "keyUsage=critical,digitalSignature,keyEncipherment,keyCertSign",
      "-addext",
      "extendedKeyUsage=serverAuth",
      "-keyout",
      keyPath,
      "-out",
      certPath,
    ],
    { stdio: "pipe" },
  );

  return { key: readFileSync(keyPath), cert: readFileSync(certPath), caPath: certPath };
}

function address(line: string): string {
  return /<([^>]*)>/.exec(line)?.[1] ?? "";
}

function listen(server: TlsServer, signal: AbortSignal): Promise<number> {
  server.listen({ port: 0, host: "127.0.0.1", signal });

  return once(server, "listening", { signal }).then(() => {
    // SAFETY: this server listens on an explicit TCP port, so address() is an AddressInfo.
    const addr = server.address() as AddressInfo | null;

    if (!addr) throw new Error("mail fixture has no TCP address");

    return addr.port;
  });
}

export const mail = defineService<MailService>({
  async *start({ signal }) {
    const dir = mkdtempSync(join(tmpdir(), "dex-mail-"));

    try {
      const { key, cert, caPath } = writeCertificate(dir);
      const messages: CapturedMail[] = [];
      const sockets = new Set<TLSSocket>();

      const track = (socket: TLSSocket) => {
        sockets.add(socket);
        socket.on("close", () => sockets.delete(socket));
        socket.on("error", () => {});
      };

      const imap = createTlsServer({ key, cert }, (socket) => {
        track(socket);
        socket.write("* OK [CAPABILITY IMAP4rev1 AUTH=PLAIN] fixture ready\r\n");
        let buffer = "";
        socket.on("data", (chunk) => {
          buffer += chunk.toString("utf8");

          while (true) {
            const end = buffer.indexOf("\r\n");

            if (end < 0) break;
            const line = buffer.slice(0, end);
            buffer = buffer.slice(end + 2);
            const match = /^(\S+)\s+(\S+)(?:\s+(.*))?$/.exec(line);

            if (!match) continue;
            const [, tag, command] = match;

            switch (command.toUpperCase()) {
              case "CAPABILITY":
                socket.write(`* CAPABILITY IMAP4rev1 AUTH=PLAIN\r\n${tag} OK CAPABILITY completed\r\n`);
                break;
              case "LOGIN":
                socket.write(`${tag} OK LOGIN completed\r\n`);
                break;
              case "SELECT":
              case "EXAMINE":
                socket.write("* FLAGS (\\Seen \\Answered \\Flagged \\Deleted \\Draft)\r\n");
                socket.write("* 0 EXISTS\r\n* 0 RECENT\r\n");
                socket.write("* OK [UIDVALIDITY 1] UIDs valid\r\n* OK [UIDNEXT 1] next UID\r\n");
                socket.write(`${tag} OK [READ-ONLY] ${command.toUpperCase()} completed\r\n`);
                break;
              case "LOGOUT":
                socket.write(`* BYE bye\r\n${tag} OK LOGOUT completed\r\n`);
                socket.end();
                break;
              default:
                socket.write(`${tag} OK completed\r\n`);
            }
          }
        });
      });

      const smtp = createTlsServer({ key, cert }, (socket) => {
        track(socket);
        socket.write("220 mail.example.test ESMTP\r\n");
        let buffer = "";
        let dataMode = false;
        let dataLines: string[] = [];
        let from = "";
        let to: string[] = [];

        const handle = (line: string) => {
          if (dataMode) {
            if (line === ".") {
              dataMode = false;
              messages.push({ from, to: [...to], data: dataLines.join("\r\n") });
              dataLines = [];
              from = "";
              to = [];
              socket.write("250 2.0.0 queued\r\n");
            } else {
              dataLines.push(line.startsWith("..") ? line.slice(1) : line);
            }

            return;
          }

          const upper = line.toUpperCase();

          if (upper.startsWith("EHLO")) {
            socket.write("250-mail.example.test\r\n250 AUTH PLAIN\r\n");
          } else if (upper.startsWith("HELO")) {
            socket.write("250 mail.example.test\r\n");
          } else if (upper.startsWith("AUTH PLAIN")) {
            const encoded = line.split(/\s+/)[2] ?? "";
            const parts = Buffer.from(encoded, "base64").toString("utf8").split("\0");
            const ok = parts.length === 3 && !!parts[1] && parts[2] === password;
            socket.write(
              ok ? "235 2.7.0 Authentication successful\r\n" : "535 5.7.8 Authentication failed\r\n",
            );
          } else if (upper.startsWith("MAIL FROM:")) {
            from = address(line);
            to = [];
            socket.write("250 2.1.0 OK\r\n");
          } else if (upper.startsWith("RCPT TO:")) {
            const rcpt = address(line);

            if (rcpt) to.push(rcpt);
            socket.write("250 2.1.5 OK\r\n");
          } else if (upper === "DATA") {
            dataMode = true;
            dataLines = [];
            socket.write("354 End data with <CR><LF>.<CR><LF>\r\n");
          } else if (upper === "QUIT") {
            socket.write("221 2.0.0 Bye\r\n");
            socket.end();
          } else {
            socket.write("250 2.0.0 OK\r\n");
          }
        };

        socket.on("data", (chunk) => {
          buffer += chunk.toString("utf8");

          while (true) {
            const end = buffer.indexOf("\r\n");

            if (end < 0) break;
            const line = buffer.slice(0, end);
            buffer = buffer.slice(end + 2);
            handle(line);
          }
        });
      });

      let imapPort: number;
      let smtpPort: number;

      try {
        [imapPort, smtpPort] = await Promise.all([listen(imap, signal), listen(smtp, signal)]);
      } catch (error) {
        imap.close();
        smtp.close();
        throw error;
      }

      yield {
        host,
        caPath,
        imapPort,
        smtpPort,
        received: () => messages.map((message) => ({ ...message, to: [...message.to] })),
      };

      for (const socket of sockets) socket.destroy();
      await Promise.all([
        new Promise<void>((resolve) => imap.close(() => resolve())),
        new Promise<void>((resolve) => smtp.close(() => resolve())),
      ]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
});
