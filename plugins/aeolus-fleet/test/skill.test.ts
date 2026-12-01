import { readFileSync } from 'node:fs';

import { ANSWER_CONTENT_TYPE, NO_TERMINAL_QUESTIONS, QUESTION_CONTENT_TYPE, sendInputSchema, setStatementInputSchema } from '@aeolus-fleet/common';
import { SHIP_PROTOCOL } from '@aeolus-fleet/core/testing';
import { describe, expect, it } from 'vitest';
import { z } from 'zod';

const claudeSkill = readFileSync(new URL('../skills/crew-a-ship/SKILL.md', import.meta.url), 'utf8');
const codexSkill = readFileSync(new URL('../skills/aeolus-fleet-crew/SKILL.md', import.meta.url), 'utf8');
const codexWake = readFileSync(new URL('../skills/aeolus-fleet-wake/SKILL.md', import.meta.url), 'utf8');
const codexShip = readFileSync(new URL('../skills/aeolus-fleet-ship/SKILL.md', import.meta.url), 'utf8');
const copilotCrew = readFileSync(new URL('../copilot-skills/crew/SKILL.md', import.meta.url), 'utf8');
const protocolRules = SHIP_PROTOCOL.split('\n').filter((line) => /^\d+\. /.test(line));

// The ship protocol lives once, in the fleet, which states it in its MCP
// instructions and its REST description; both skills point to it and hold
// only what the plugin adds.

describe('the crew-a-ship skill', () => {
  it('gives a setStatement example and a reply example the fleet accepts, so a fresh session gets them right at once (#478)', () => {
    const examples = (skill: string) => [...skill.matchAll(/`(\{"[^`]*\})`/g)].map((match) => match[1] ?? '');
    // The examples hold placeholders; fill the ones with a format of their own as a session would.
    const filled: Record<string, string> = { name: 'a-name', inReplyTo: 'msg_01m7k9nka3stfxsbx1da02d6qn' };
    const parse = (example: string | undefined): unknown => JSON.parse(example ?? 'null', (key, value: unknown) => (typeof value === 'string' && value.startsWith('<') && filled[key] !== undefined ? filled[key] : value));
    for (const skill of [claudeSkill, codexSkill]) {
      const statement = examples(skill).find((example) => example.includes('"capabilities"'));
      const reply = examples(skill).find((example) => example.includes('"inReplyTo"'));
      expect(setStatementInputSchema.safeParse(parse(statement)).success).toBe(true);
      expect(sendInputSchema.safeParse(parse(reply)).success).toBe(true);
      expect(z.object({ inReplyTo: z.string() }).parse(JSON.parse(reply ?? '{}')).inReplyTo).toContain('messageId');
    }
  });

  it('says in one line that "isForced": true on a send changes or stops what a busy ship does now, and points to the protocol for the rule', () => {
    const line = claudeSkill.split('\n').find((l) => l.includes('"isForced":true'));
    expect(line).toContain('busy ship');
    expect(line).toContain('messages:force');
    expect(line).toContain('the protocol');
    expect(codexSkill).toContain('"isForced":true');
    expect(codexSkill).toContain('messages:force');
  });

  it('has the session fetch the ship protocol from the fleet through aeolus-fleet.sh, and holds none of its rules', () => {
    expect(claudeSkill).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" protocol');
    for (const rule of protocolRules) {
      expect(claudeSkill).not.toContain(rule);
    }
  });

  it('makes every fleet call through aeolus-fleet.sh, and never has the session read or pass the crew token', () => {
    for (const call of ['receive', 'ack', 'pong', 'send', 'report', 'inbox', 'whoami', 'deregister']) {
      expect(claudeSkill).toContain(`\`${call}`);
    }
    expect(claudeSkill).toContain('aeolus-fleet.sh" send -');
    expect(claudeSkill).toContain('Never read the identity file, and never pass a crew token');
    expect(claudeSkill).not.toMatch(/crewToken line|pass it to every fleet call/);
  });

  it('tells a Copilot session to run each script as its start context says, and to state no model itself (CC5, CC11)', () => {
    expect(claudeSkill).toContain(
      'In Copilot, run each script below with the variables the SessionStart context names before it, where it says "${CLAUDE_PLUGIN_ROOT}/scripts/": Copilot does not fill that in.',
    );
    expect(claudeSkill).toContain('In Copilot, the plugin states the model on every send, meeting open and add: state none yourself.');
  });

  it('tells a Copilot session to start the watcher as a detached background shell, and to read its output when its completion wakes the session (CC12)', () => {
    expect(claudeSkill).toContain('In Copilot, start it as a detached background shell (the shell tool with mode async and detach true): its completion wakes the session.');
    expect(claudeSkill).toContain('When the watcher finishes, you are woken with its output (in Copilot, read the detached shell\'s output first):');
    expect(claudeSkill).not.toContain('Copilot runs no watcher');
  });

  it("lists a meeting's calls through aeolus-fleet.sh, open and add stating the model, and says how a session takes part (decision 0061)", () => {
    for (const skill of [claudeSkill, codexSkill]) {
      for (const call of [
        'openMeeting', 'meeting', 'requestMic', 'withdrawMicRequest', 'releaseMic', 'giveMic', 'takeMic', 'setMicPattern',
        'addToMeeting', 'leaveMeeting', 'rejoinMeeting', 'revokeFromMeeting', 'transferMeeting', 'nameModerator', 'endMeeting',
      ]) {
        expect(skill).toContain(`\`${call}\``);
      }
      expect(skill).toContain('`openMeeting` and `addToMeeting` state the model as a send does');
      expect(skill).toContain('contribute with `send -` to `{"kind":"meeting","meetingId":"<its id>"}`, never with inReplyTo');
      expect(skill).toContain('Not holding the mic and with nothing to request, end your turn.');
    }
  });

  it('explains calls, reading contributions and queued mic words', () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain('`openCall`');
      expect(skill).toContain('`ackMeetingUpTo`');
      expect(skill).toContain('answer a call with `send` and its `callId`, without the mic');
      expect(skill).toContain('`requestMic` with `payload`');
    }
  });

  it('has participants request the mic when a meeting contribution asks, in both harnesses (#610)', () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain('When a meeting contribution asks participants to request the mic, request it now; do not wait to be given it.');
    }
  });

  it('keeps meeting deliveries out of the Codex instruction to reply to the sender (#610)', () => {
    expect(codexSkill).toContain('Handle it; outside a meeting, answer by senderName with inReplyTo.');
    expect(codexSkill).not.toContain('Handle it, and answer by senderName with inReplyTo.');
  });

  it('has the Codex wake skill follow the crew skill for meeting deliveries (#610)', () => {
    expect(codexWake).toContain('For a delivery naming a meetingId, follow the `aeolus-fleet-crew` meeting guidance instead of replying to its sender.');
  });

  it('has a Codex session fetch the same protocol from the fleet, holding none of the rules, with its Codex crew line and harness', () => {
    expect(codexSkill).toContain('`scripts/aeolus-fleet.sh protocol`');
    for (const rule of protocolRules) {
      expect(codexSkill).not.toContain(rule);
    }
    expect(codexSkill).toContain('$aeolus-fleet-crew');
    expect(codexSkill).toContain('harness `codex`');
    expect(codexSkill).not.toContain('Receive, pong each operator ping');
  });

  it('has a crewed session send every other question to the sender of its task, never through an interactive question form, in both harnesses (#457)', () => {
    expect(claudeSkill).toContain('Every other question goes to the sender of your task with `send -`, never through AskUserQuestion or another interactive question form.');
    expect(codexSkill).toContain('Every other question goes to the sender of your task with `send -`, never through request_user_input or another interactive question form.');
  });

  it('tells a crewed session, in both harnesses, that a question for the operator goes to argo as a question, sent with aeolus-ask.sh, withdrawn or replaced by its uuid, and answered by a reply (#684)', () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain(QUESTION_CONTENT_TYPE);
      expect(skill).toContain(ANSWER_CONTENT_TYPE);
      expect(skill).toMatch(/aeolus-ask\.sh"? ask /);
      expect(skill).toMatch(/aeolus-ask\.sh"? withdraw <questionId>/);
      expect(skill).toMatch(/aeolus-ask\.sh"? replace <questionId>/);
      expect(skill).toContain('a reply to the question');
    }
    expect(claudeSkill).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-ask.sh" ask');
    expect(codexSkill).toContain('`scripts/aeolus-ask.sh ask');
  });

  it('tells an agent owner, in both harnesses, to decide or pass up every approval request, passing with aeolus-ask.sh pass and deciding with decidedBy (approval path 4.4)', () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain('`approval`');
      expect(skill).toMatch(/aeolus-ask\.sh"? pass <questionId>/);
      expect(skill).toContain('`decidedBy`');
      expect(skill).toContain('{ "kind": "agent", "name": "<your ship name>" }');
      expect(skill).toContain('the plugin relays');
    }
  });

  it('tells an agent owner, in both harnesses, to read whoami afresh before deciding, and never to decide with no person at the root (approval path 4.4)', () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain('Before you decide, read `whoami` afresh');
      expect(skill).toContain('when its `ownerRoot` is not `person`, do not decide: pass it up');
      expect(skill).toContain('answers the child with the no-person denial and asks nobody');
      expect(skill).toContain('decide only a request whose sender is the ship its `approval.chain` lists last');
    }
  });

  it('says ask over the fleet once, in the trierarch line, not again after it, in both harnesses (#598)', () => {
    expect(claudeSkill.match(/over the fleet/g)).toHaveLength(1);
    expect(codexSkill.match(/over the fleet/g)).toHaveLength(1);
  });

  it("tells every crewed session, in both harnesses, the line the trierarch gives its sessions: no human reads its terminal, ask over the fleet, and its ship's owner for what only a human can answer (#585)", () => {
    expect(claudeSkill).toContain(NO_TERMINAL_QUESTIONS);
    expect(codexSkill).toContain(NO_TERMINAL_QUESTIONS);
  });

  it("sends a question for its ship's owner to the owner's ship, never to argo alone, in both harnesses (decision 0045)", () => {
    for (const skill of [claudeSkill, codexSkill]) {
      expect(skill).toContain("A question for your ship's owner goes to the owner's ship as a question");
      expect(skill).not.toContain('goes to argo as a question');
    }
  });

  it('tells a Claude Code session to run a command that takes more than a few minutes as a background task with a self-message as its last step, end its turn, and read the log when the self-message wakes it (#270)', () => {
    expect(claudeSkill).toContain('A command expected to take more than a few minutes');
    expect(claudeSkill).toContain('as a Bash background task (run_in_background)');
    expect(claudeSkill).toContain('"selector":{"kind":"ship","name":"<your own ship name from whoami>"}');
    expect(claudeSkill).toContain('"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" send -');
    expect(claudeSkill).toContain('the exit code and the log path');
    expect(claudeSkill).toContain('End your turn right after starting it');
    expect(claudeSkill).toContain('read the log and carry on');
  });

  it('warns that a command detached from the session cannot send its self-message, since the ship socket refuses a process that is no descendant of the session (#270)', () => {
    expect(claudeSkill).toContain('Never detach it with setsid, nohup or a trailing &');
    expect(claudeSkill).toContain("This socket answers only its ship's own session");
  });

  it('tells a Codex session that a long command cannot yet send a self-message after the turn ends, and names the refusal (#270, #273)', () => {
    expect(codexSkill).toContain('A command expected to take more than a few minutes cannot yet be run in the background with a self-message in Codex');
    expect(codexSkill).toContain("This socket answers only its ship's own session");
    expect(codexSkill).not.toContain('setsid nohup bash -c');
  });

  it('tells a squadron member how to check in, take up its role, report and stand down', () => {
    const skill = claudeSkill;

    expect(skill).toContain('## A squadron member');
    expect(skill).toContain('application/vnd.aeolus.squadron.check-in+json');
    expect(skill).toContain('application/vnd.aeolus.squadron.role+json');
    expect(skill).toContain('application/vnd.aeolus.squadron.on-station+json');
    expect(skill).toContain('application/vnd.aeolus.squadron.stand-down+json');
    expect(skill).toContain('report at least once per check-in interval');
  });

  it('tells a squadron member to keep the check-in interval its role message gives, in both harnesses', () => {
    expect(claudeSkill).toContain('aeolus-identity.sh" check-in <interval>');
    expect(codexSkill).toContain('`scripts/aeolus-identity.sh check-in <interval>`');
  });

  it('tells a standing-down member to ack the stand-down on receipt, finish its work, then send stood-down to its flagship', () => {
    const skill = claudeSkill;

    expect(skill).toContain('ack it on receipt');
    expect(skill).toContain(
      'send the flagship a message with contentType `application/vnd.aeolus.squadron.stood-down+json`, payload `{"squadron":"<squadron>"}` and inReplyTo the stand-down',
    );
  });

  it('tells a member whose role message says standingDown to stand down too, inReplyTo the role message', () => {
    expect(claudeSkill).toContain('If the role message says `"standingDown": true`, the squadron already stands down');
  });

  it('tells a squadron member to state the exact model it runs at check-in', () => {
    expect(claudeSkill).toContain('payload `{"squadron":"<squadron>","model":"<model>"}`, where <model> is the exact model id this session runs');
  });

  it('tells the session that a message the watcher handed over comes into its turn acknowledged, never by its own receive (#756)', () => {
    expect(claudeSkill).toContain(
      '"is handed to this session" (exit 0): the watcher received a message for this ship. Do not receive or ack it: the plugin acknowledges it and puts it into your turn at your next tool call, or when you end your turn.',
    );
  });

  it('tells a pushed session to read a handed message by the delivery id its line names when its body is not in the turn (#342)', () => {
    expect(claudeSkill).toContain(
      '`delivery <deliveryId>`, to read a delivery the plugin acknowledged for you again, whole: when a line that hands a message over names its delivery and its body is not in your turn by your next tool call',
    );
  });

  it("tells a session on a pushed lease to receive and ack nothing, in both harnesses: the message comes into the turn through the plugin's hooks (#756)", () => {
    expect(claudeSkill).toContain(
      'When "${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-identity.sh" show says `delivery: pushed`, receive and ack nothing: the watcher or the trierarch hands each message over, and it comes into your turn through the plugin\'s hooks. Otherwise handle what waits:',
    );
    expect(codexSkill).toContain(
      'When `scripts/aeolus-identity.sh show` says `delivery: pushed`, receive and ack nothing: the wake bridge or the trierarch hands each message over, and it comes into the turn through the plugin\'s hooks with the prompt the bridge queues or the line the trierarch types.',
    );
  });

  it('tells the session to start the watcher again when it exits 6 at its 2-hour limit', () => {
    expect(claudeSkill).toContain('"for almost 2 hours" (exit 6): start the watcher again, as in step 3. That is all.');
  });

  it('tells a session the trierarch wakes to start no watcher, in both harnesses', () => {
    expect(claudeSkill).toContain('When "${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-identity.sh" show says `wakes: the trierarch`, start no watcher and end your turn: the trierarch wakes this session.');
    expect(codexSkill).toContain('When `scripts/aeolus-identity.sh show` says `wakes: the trierarch`, start no wake: the trierarch wakes this session.');
  });
});

// LEASE_ENDED for a crew token the identity file no longer holds says nothing
// about the folder's new crew: only the scripts, which know the token they
// used, may forget the ship. A session never deletes the identity file on it.
describe('LEASE_ENDED in the skills', () => {
  const leaseEndedLines = (skill: string) => skill.split('\n').filter((line) => line.includes('LEASE_ENDED'));

  it('has a Claude Code session stop calling the fleet, the plugin having forgotten the ship, and delete no identity file', () => {
    expect(leaseEndedLines(claudeSkill).join('\n')).toContain('the plugin already forgot the ship');
    for (const line of leaseEndedLines(claudeSkill)) {
      expect(line).not.toContain('delete');
    }
  });

  it('has a Codex session do the same in $aeolus-fleet-crew, $aeolus-fleet-wake and $aeolus-fleet-ship', () => {
    expect(leaseEndedLines(codexSkill).join('\n')).toContain('the plugin already forgot the ship');
    for (const line of [codexSkill, codexWake, codexShip].flatMap(leaseEndedLines)) {
      expect(line).not.toContain('delete');
    }
  });
});

// A Copilot session pastes the Copilot crew line the console shows (design
// harnesses/cursor-copilot, S6): its skill registers with harness copilot and
// hands over to crew-a-ship, which holds the rest.
describe('the Copilot crew skill', () => {
  it("takes the Copilot crew line, /aeolus-fleet:crew with the fleet URL, ship id, secret and a squadron id for a member, as Copilot names the plugin's crew skill", () => {
    expect(copilotCrew).toContain('name: crew');
    expect(copilotCrew).toContain('A Copilot crew line is `/aeolus-fleet:crew <fleetUrl> <shipId> <secret> [<squadronId>]`.');
  });

  it("runs register with the variables the SessionStart context names, so the ship is crewed with harness copilot, and stops when the plugin's hooks are not active", () => {
    expect(copilotCrew).toContain('The SessionStart context must say `Aeolus Fleet Copilot hooks are active`');
    expect(copilotCrew).toContain('Run every script below with the variables the SessionStart context names before it');
    expect(copilotCrew).toContain("aeolus-fleet.sh register '<fleetUrl>' '<shipId>' '<secret>' '<location>'");
    expect(copilotCrew).toContain('It registers with harness `copilot`');
  });

  it('never registers a folder that already crews a ship, and never repeats the secret', () => {
    expect(copilotCrew).toContain('If it shows a ship, this folder already crews it');
    expect(copilotCrew).toContain('Never write the secret into a file and never repeat it in your answer.');
  });

  it('goes on as crew-a-ship says, holding none of the protocol, and starts the watcher as a detached background shell (CC12)', () => {
    expect(copilotCrew).toContain('go on as the Aeolus Fleet crew-a-ship skill says');
    expect(copilotCrew).toContain('start the watcher as a detached background shell');
    for (const rule of protocolRules) {
      expect(copilotCrew).not.toContain(rule);
    }
  });
});
