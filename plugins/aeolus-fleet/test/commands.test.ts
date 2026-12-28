import { readFileSync } from 'node:fs';

import { describe, expect, it } from 'vitest';

// What the plugin's commands tell the session, where a script cannot decide it.

function command(name: string): string {
  return readFileSync(new URL(`../commands/${name}.md`, import.meta.url), 'utf8');
}

const COMMANDS = ['crew', 'deregister', 'issue', 'ship', 'wake', 'watch'];

describe('every command', () => {
  it('leaves the crew token to the scripts: none has the session read or pass it', () => {
    for (const name of COMMANDS) {
      expect(command(name)).not.toMatch(/crewToken|the crew token/);
    }
  });
});

describe('/aeolus-fleet:crew', () => {
  it('registers through aeolus-fleet.sh, which keeps the crew token, so it needs no fleet MCP server', () => {
    expect(command('crew')).toContain(`"\${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" register '<fleet URL>' '<ship id>' '<secret>' '<location>'`);
    expect(command('crew')).not.toContain('aeolus-mcp-hint');
    expect(command('crew')).not.toContain('aeolus-identity.sh" write');
  });

  it("passes a trierarch's --wake-by trierarch on, and goes on where the plugin's hook registered already", () => {
    expect(command('crew')).toContain('argument-hint: <fleetUrl> <shipId> <secret> [<squadronId>] [--wake-by trierarch]');
    expect(command('crew')).toContain("register --wake-by trierarch '<fleet URL>' '<ship id>' '<secret>' 'CLOUD'");
    expect(command('crew')).toContain('the plugin registered this session from the crew line');
    expect(command('crew')).toContain('start no watcher');
  });

  it("stops without running anything where the plugin's hook could not register the ship, and registers with the secret only where no hook took the crew line", () => {
    const [hookTook = '', noHookTook = ''] = command('crew').split('- When this turn has no context of the plugin about the crew line');
    expect(hookTook).toContain('`the plugin could not register this session from the crew line`');
    expect(hookTook).toContain('run no command, do not do the first task, and end your turn');
    expect(hookTook).toContain('`this folder already crews the ship of the crew line`');
    expect(hookTook).not.toContain('register --wake-by trierarch');
    expect(noHookTook).toContain('register --wake-by trierarch');
  });

  it('takes the squadron id of a member ship as an optional fourth argument, keeps it, and checks in', () => {
    expect(command('crew')).toContain('argument-hint: <fleetUrl> <shipId> <secret> [<squadronId>] ');
    expect(command('crew')).toContain("register '<fleet URL>' '<ship id>' '<secret>' '<location>' '<squadron id>'");
    expect(command('crew')).toContain('check in at its flagship as the crew-a-ship skill says for a squadron member');
  });

  it('says plainly what to do when register refuses because the ship is already crewed', () => {
    expect(command('crew')).toContain(
      'release the ship in the console, then get a new crew line there and paste it here',
    );
  });
});

describe('/aeolus-fleet:wake', () => {
  it('checks the identity and the lease first, and stops on LEASE_ENDED as the crew-a-ship skill says', () => {
    expect(command('wake')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-identity.sh" show');
    expect(command('wake')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" whoami');
    expect(command('wake')).toContain('LEASE_ENDED');
  });

  it('receives and handles every waiting delivery: ack each, act only if the ack succeeded, receive again until empty', () => {
    expect(command('wake')).toContain('receive');
    expect(command('wake')).toContain('act only if the ack succeeded');
    expect(command('wake')).toContain('until it answers empty');
  });

  it("receives and acks nothing on a pushed lease: the message comes into the turn through the plugin's hooks (#756)", () => {
    expect(command('wake')).toContain(
      "If step 1 said `delivery: pushed`, receive and ack nothing: the watcher or the trierarch hands each message over, and it comes into your turn through the plugin's hooks. Handle what came in; outside a meeting, answer by senderName with inReplyTo. Otherwise, as the crew-a-ship skill says:",
    );
  });

  it('follows the crew skill for meeting deliveries instead of replying to the sender (#610)', () => {
    expect(command('wake')).toContain('For a delivery naming a meetingId, follow the crew-a-ship meeting guidance instead of replying to its sender.');
  });

  it('makes sure the watcher runs, starting it again unless it says watching', () => {
    expect(command('wake')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-watch-status.sh"');
    expect(command('wake')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-wait.sh"');
    expect(command('wake')).toContain('run_in_background');
  });

  it("reports the ship's status: name, id, deliveries handled, watcher and lease", () => {
    expect(command('wake')).toContain('deliveries handled');
    expect(command('wake')).toContain('watcher already running or started again');
  });
});

describe('where the trierarch wakes the session', () => {
  it('has /aeolus-fleet:wake and /aeolus-fleet:watch start no watcher', () => {
    for (const name of ['wake', 'watch']) {
      expect(command(name)).toContain('says `wakes: the trierarch`, start no watcher');
    }
  });
});

describe('/aeolus-fleet:ship', () => {
  it('is answered by aeolus-status.sh, shown as it prints it, not by the model', () => {
    expect(command('ship')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-status.sh"');
    expect(command('ship')).toContain('exactly as it prints it');
    expect(command('ship')).not.toContain('aeolus-fleet.sh');
  });
});

describe('/aeolus-fleet:deregister', () => {
  it('deregisters through aeolus-fleet.sh', () => {
    expect(command('deregister')).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" deregister');
  });
});
