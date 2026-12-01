import { describe, expect, it } from "vitest";
import {
  STALE_AFTER_MS,
  agentHealth,
  approvalHeader,
  approverSnippet,
  b64url,
  challengeIsFor,
  credentialsFor,
  fromB64url,
  bandwidth,
  compactDuration,
  crumbs,
  countdown,
  enrollCommand,
  groupAgents,
  isolation,
  normalizePin,
  parentPath,
  permString,
  rootName,
  validAgentName,
  validAgentPath,
  validEntryName,
  validExpectedHost,
  validMode,
} from "../agents";

const PIN = "sha256:" + "A".repeat(40) + "b+/";

const rec = (over: Partial<AgentRecord>): AgentRecord => ({
  agentId: "a",
  name: "a",
  state: "active",
  expectedHost: "",
  reportedHost: "",
  enrolledFrom: "",
  createdUnixMs: 0,
  approvedUnixMs: 0,
  revokedUnixMs: 0,
  connected: false,
  ...over,
});

const session = (last: number): AgentSession => ({
  agentId: "a",
  pin: PIN,
  remoteAddr: "10.8.0.7:4000",
  agentVersion: "0.1.0",
  os: "linux",
  arch: "x86_64",
  hostname: "web-1",
  connectedUnixMs: 1000,
  lastHeartbeatUnixMs: last,
});

describe("agentHealth", () => {
  const now = 1_000_000;
  it("is idle for pending and revoked agents", () => {
    expect(agentHealth(rec({ state: "pending" }), now)).toBe("idle");
    expect(agentHealth(rec({ state: "revoked" }), now)).toBe("idle");
  });
  it("is danger for an active agent with no session", () => {
    expect(agentHealth(rec({}), now)).toBe("danger");
    expect(agentHealth(rec({ connected: true }), now)).toBe("danger");
  });
  it("tracks heartbeat freshness", () => {
    expect(
      agentHealth(rec({ connected: true, session: session(now - 1000) }), now)
    ).toBe("ok");
    expect(
      agentHealth(
        rec({ connected: true, session: session(now - STALE_AFTER_MS - 1) }),
        now
      )
    ).toBe("warn");
  });
  it("falls back to the connect time before the first heartbeat", () => {
    const s = { ...session(0), connectedUnixMs: now - 500 };
    expect(agentHealth(rec({ connected: true, session: s }), now)).toBe("ok");
  });
});

describe("normalizePin", () => {
  it("accepts a bare pin and a pasted terminal line", () => {
    expect(normalizePin(PIN)).toBe(PIN);
    expect(normalizePin(`  fingerprint: ${PIN}\n`)).toBe(PIN);
    expect(normalizePin(`Fingerprint:${PIN}`)).toBe(PIN);
  });
  it("rejects anything else", () => {
    for (const bad of [
      "",
      "sha256:short",
      PIN + "=",
      PIN.slice(7),
      `md5:${PIN.slice(7)}`,
      `agent id: ${PIN}`,
    ])
      expect(normalizePin(bad)).toBe("");
  });
});

describe("formatting", () => {
  it("compacts durations", () => {
    expect(compactDuration(-5)).toBe("0s");
    expect(compactDuration(12_400)).toBe("12s");
    expect(compactDuration(5 * 60_000)).toBe("5m");
    expect(compactDuration(3 * 3_600_000)).toBe("3h");
    expect(compactDuration(3 * 86_400_000)).toBe("3d");
  });
  it("counts down to expiry", () => {
    expect(countdown(10_000 + 125_000, 10_000)).toBe("2:05");
    expect(countdown(10_500, 10_000)).toBe("0:01");
    expect(countdown(10_000, 10_000)).toBe("");
    expect(countdown(0, 10_000)).toBe("");
  });
  it("builds a single-argument enroll command", () => {
    expect(enrollCommand("fbe1.a.b.c@10.8.0.1:8443")).toBe(
      "sudo filebrowser-agent enroll 'fbe1.a.b.c@10.8.0.1:8443'"
    );
    expect(enrollCommand("x'y")).toBe(
      `sudo filebrowser-agent enroll 'x'\\''y'`
    );
  });
});

describe("groupAgents and validation", () => {
  it("groups by state and sorts by name", () => {
    const g = groupAgents([
      rec({ name: "b" }),
      rec({ name: "a" }),
      rec({ name: "p", state: "pending" }),
      rec({ name: "r", state: "revoked" }),
      rec({ name: "u", state: "unknown" }),
    ]);
    expect(g.active.map((a) => a.name)).toEqual(["a", "b"]);
    expect(g.pending.map((a) => a.name)).toEqual(["p"]);
    expect(g.revoked.map((a) => a.name)).toEqual(["r"]);
  });
  it("mirrors fbhub's name and host rules", () => {
    expect(validAgentName("web-1.prod_a")).toBe(true);
    expect(validAgentName("")).toBe(false);
    expect(validAgentName("a b")).toBe(false);
    expect(validAgentName("a".repeat(65))).toBe(false);
    expect(validExpectedHost("")).toBe(true);
    expect(validExpectedHost("web-1.example")).toBe(true);
    expect(validExpectedHost("web/1")).toBe(false);
  });
});

describe("browsing helpers", () => {
  it("builds breadcrumbs and parents", () => {
    expect(crumbs("/")).toEqual([{ label: "/", path: "/" }]);
    expect(crumbs("/logs/app/x.log")).toEqual([
      { label: "/", path: "/" },
      { label: "logs", path: "/logs" },
      { label: "app", path: "/logs/app" },
      { label: "x.log", path: "/logs/app/x.log" },
    ]);
    expect(parentPath("/logs/app")).toBe("/logs");
    expect(parentPath("/logs")).toBe("/");
    expect(parentPath("/")).toBe("/");
  });

  it("refuses paths the server would refuse", () => {
    for (const ok of ["/", "/logs", "/logs/a b/ç.txt", "/r/..x"]) {
      expect(validAgentPath(ok)).toBe(true);
    }
    for (const bad of [
      "",
      "logs",
      "//",
      "/logs/",
      "/logs//a",
      "/logs/.",
      "/logs/../etc",
      "/a\u0000b",
      "/a\nb",
      "/bad root",
      "/" + "a".repeat(65),
    ]) {
      expect(validAgentPath(bad)).toBe(false);
    }
  });

  it("formats permissions and bandwidth", () => {
    expect(permString(0o755, "dir")).toBe("drwxr-xr-x");
    expect(permString(0o640, "file")).toBe("-rw-r-----");
    expect(permString(0o777, "symlink")).toBe("lrwxrwxrwx");
    expect(permString(0, "other")).toBe("?---------");
    expect(bandwidth(0)).toBe("∞");
    expect(bandwidth(50 * 1024 * 1024)).toBe("50 MiB/s");
    expect(bandwidth(1536)).toBe("1.5 KiB/s");
    expect(bandwidth(10)).toBe("10 B/s");
  });
});

describe("write helpers", () => {
  it("finds the root of a path", () => {
    expect(rootName("/")).toBe("");
    expect(rootName("/up")).toBe("up");
    expect(rootName("/up/a/b")).toBe("up");
  });

  it("accepts only names the agent accepts", () => {
    for (const ok of ["a.txt", "a b", ".hidden", "ç", "a".repeat(255)]) {
      expect(validEntryName(ok)).toBe(true);
    }
    for (const bad of [
      "",
      ".",
      "..",
      "a/b",
      "a\nb",
      "\u0000",
      "a".repeat(256),
      "é".repeat(128),
    ]) {
      expect(validEntryName(bad)).toBe(false);
    }
  });

  it("accepts only plain permission bits", () => {
    for (const ok of ["644", "000", "777", "750"])
      expect(validMode(ok)).toBe(true);
    for (const bad of ["", "64", "4755", "888", "rwx", "0o644"])
      expect(validMode(bad)).toBe(false);
  });
});

describe("isolation", () => {
  const base = {
    roots: [],
    maxStreams: 4,
    maxBandwidthBps: 0,
    rpcTimeoutSecs: 120,
    denyGlobs: [],
  };
  it("trusts only a Landlock report", () => {
    expect(isolation(undefined)).toBeNull();
    expect(isolation({ ...base, isolation: "landlock (abi 6, full)" })).toEqual(
      { ok: true, detail: "landlock (abi 6, full)" }
    );
    expect(
      isolation({ ...base, isolation: "none: Landlock is Linux-only" })?.ok
    ).toBe(false);
    expect(isolation({ ...base, isolation: "" })).toEqual({
      ok: false,
      detail: "not reported",
    });
  });
});

describe("passkey helpers", () => {
  it("round-trips base64url", () => {
    const bytes = new Uint8Array([0, 251, 255, 62, 63, 1]);
    const s = b64url(bytes);
    expect(s).not.toMatch(/[+/=]/);
    expect(Array.from(fromB64url(s))).toEqual(Array.from(bytes));
    expect(Array.from(fromB64url(s + "=="))).toEqual(Array.from(bytes));
  });

  it("builds a valid approver snippet", () => {
    const t = approverSnippet({
      name: 'al"ice\n',
      credentialId: "Y3JlZA",
      publicKey: "MFkw==",
      rpId: "files.example.com",
      origin: "https://files.example.com",
    });
    expect(t).toBe(
      [
        "[[approvers]]",
        'name = "al\\"ice"',
        'credential_id = "Y3JlZA"',
        'public_key = "MFkw=="',
        'rp_id = "files.example.com"',
        'origins = ["https://files.example.com"]',
      ].join("\n")
    );
  });

  it("picks the credentials this site can answer", () => {
    const allow = [
      { rpId: "files.example.com", credentialId: "a" },
      { rpId: "example.com", credentialId: "b" },
      { rpId: "other.org", credentialId: "c" },
    ];
    expect(
      credentialsFor(allow, "files.example.com").map((c) => c.credentialId)
    ).toEqual(["a", "b"]);
    expect(credentialsFor(allow, "x.org")).toEqual([]);
  });

  it("encodes an upload's approval header as unpadded base64url JSON", () => {
    const a = {
      nonce: "bm9uY2U",
      approval: {
        credentialId: "Y3JlZA",
        authenticatorData: "YQ",
        clientDataJSON: "Yg",
        signature: "c2ln",
      },
    };
    const h = approvalHeader(a);
    expect(h).toMatch(/^[A-Za-z0-9_-]+$/);
    expect(JSON.parse(new TextDecoder().decode(fromB64url(h)))).toEqual(a);
  });
});

describe("challengeIsFor (B1)", () => {
  const nonce = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE";
  const intentOf = (agent: string, op: string, args: string) =>
    `fbagent-approve/2\nop=${op}\nagent=${agent}\n${args}object=file:1:2:3:4\nnonce=${nonce}\nexpires=5\n`;
  const sha = async (s: string) =>
    b64url(
      new Uint8Array(
        await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s))
      )
    );
  const challenge = async (intent: string, hashed = intent) =>
    ({
      intent,
      challenge: await sha(hashed),
      nonce,
      expiresUnixMs: 5,
      allow: [],
    }) as AgentChallenge;
  const del: AgentApprovalOp = {
    op: "delete",
    path: "/r/tmp/a.txt",
    recursive: false,
  };
  const delArgs = "path=/r/tmp/a.txt\nrecursive=false\n";

  it("accepts the challenge for exactly the chosen operation", async () => {
    expect(
      await challengeIsFor(
        await challenge(intentOf("ag", "delete", delArgs)),
        del,
        "ag"
      )
    ).toBe(true);
    const mv: AgentApprovalOp = {
      op: "rename",
      from: "/r/a",
      to: "/r/b",
      replace: true,
    };
    expect(
      await challengeIsFor(
        await challenge(
          intentOf(
            "ag",
            "rename",
            "from=/r/a\nto=/r/b\nreplace=true\nreplaces=file:1:9:3:4\n"
          )
        ),
        mv,
        "ag"
      )
    ).toBe(true);
  });

  it("refuses a swapped operation, agent, argument or hash", async () => {
    const swapped = intentOf("ag", "delete", "path=/r\nrecursive=true\n");
    for (const ch of [
      await challenge(swapped),
      await challenge(intentOf("ag", "delete", delArgs), swapped),
      await challenge(intentOf("other", "delete", delArgs)),
      await challenge(intentOf("ag", "delete", delArgs + "from=/r/x\n")),
      await challenge(intentOf("ag", "overwrite", "path=/r/tmp/a.txt\n")),
      await challenge(intentOf("ag", "delete", delArgs).replace("/2", "/1")),
      await challenge(intentOf("ag", "delete", delArgs + "evil=1\n")),
    ]) {
      expect(await challengeIsFor(ch, del, "ag")).toBe(false);
    }
  });
});
