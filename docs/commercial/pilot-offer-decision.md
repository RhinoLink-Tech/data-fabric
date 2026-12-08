# Paid-pilot offer and decision kit

[中文](pilot-offer-decision-zh.md) · Tracking: [#459](https://github.com/RhinoLink-Tech/data-fabric/issues/459)

## Status and purpose

**Preparation only — not a published price list, quote, agreement, paid trial,
purchase order, or support commitment.** This kit makes a later commercial
conversation specific and comparable without inventing customer demand. It must
be completed with a relevant decision maker before it can count as #459
evidence.

The current community project has no response-time or uptime promise; see
[SUPPORT.md](../../SUPPORT.md). Nothing in this document adds an SLA, changes
the Apache-2.0 license, authorizes a hosted service, or commits a maintainer to
handle customer credentials or business data.

## Maintainer scope-adjustment decision — 2026-12-08

**Decision: Change — defer paid-adoption validation for the current product
cycle.** The maintainer has decided not to send a quote, solicit a paid pilot,
or add a paid-support, managed-hosting, billing, or SLA commitment to the
current open-source release path.

This is an explicit scope decision, not evidence that the purchasing hypothesis
was validated or rejected by a customer. No concrete offer was sent or reviewed
by a buyer; no customer, quote, agreement, payment, revenue, support-cost
estimate, or commercial response is recorded. The project therefore makes no
claim about willingness to pay, repeatable paid demand, or commercial viability.

The published support boundary remains the community boundary in
[SUPPORT.md](../../SUPPORT.md): self-hosted users retain data, credentials,
identity, network, operations, and production decisions. The draft offer card
stays as preparation material only and must not be presented as an available
service.

Reopen commercial validation only when all of the following are true: a
relevant economic-buyer role identifies a measurable recurring problem; a
repeatable approved task and self-hosted responsibility boundary exist; a fixed
scope, price, term, and support limit are approved by the maintainer; and the
maintainer explicitly authorizes external commercial outreach. At that point,
open a new issue with the new evidence rather than treating this deferred work
as an existing offer.

## Purchasing hypothesis to test

| Field | Draft hypothesis — verify or reject with the decision maker |
| --- | --- |
| Economic buyer | The team accountable for data-platform operations, AI application delivery, or governed data access. Record an actual role, not a name, in the private record. |
| User and operator | An AI/application user needs an answer; a data or platform operator owns source access, identity, and policy. These may be different roles. |
| Problem worth paying to reduce | Repeated, manual setup of read-only source access and duplicate per-application data-connection work creates integration effort, governance review, and support burden. |
| Measurable result | One approved read-only task reaches a correct, authorized result; a second application reuses the same governed source/policy; actual operator and maintainer effort are recorded. |
| Transfer boundary | Customer retains hosting, data, identity-provider administration, database credentials, access approval, and production decisions. The pilot can provide bounded installation and diagnostic guidance only. |
| Disproof | The buyer cannot identify a measurable cost/problem, rejects the responsibility split, needs unsupported write/availability/compliance guarantees, or the measured support burden exceeds the proposed scope. |

Do not promote a connector count, a synthetic demonstration, an installation, or
a willingness statement into proof that this hypothesis is true.

## Draft offer card — must be approved before it is sent

Fill every `TO_BE_APPROVED` field before an external conversation. A range,
“free,” or a verbal estimate is not a concrete offer; record one currency and
one price, including whether tax is included.

| Field | Draft value |
| --- | --- |
| Offer name | Fixed-scope self-hosted Data Fabric evaluation pilot |
| Customer / decision-maker role | `TO_BE_APPROVED` |
| Commercial term | `TO_BE_APPROVED` (suggested: two calendar weeks from approved environment access) |
| Price and currency | `TO_BE_APPROVED` — one fixed amount, tax treatment stated |
| Deliverable 1 | One selected, documented self-hosted deployment profile installed in a customer-approved non-production environment. |
| Deliverable 2 | One approved read-only source/task profile, with its identity and policy boundary documented. |
| Deliverable 3 | One first-result run plus one second-application reuse attempt, both recorded against pre-agreed correctness and deny rules. |
| Deliverable 4 | A redacted outcome and effort summary: continue, change, or stop. |
| Included support | A fixed number of scheduled onboarding/diagnostic sessions: `TO_BE_APPROVED`; written guidance for reproducible configuration errors only. |
| Out of scope | Data migration/ELT, writes, managed hosting, 24×7 operations, on-call incident response, universal connector compatibility, security certification, legal/compliance advice, custom feature development, and production availability guarantees. |
| Customer responsibilities | Approved environment and data boundary; least-privilege source identity; IdP/network/DNS/TLS ownership; a task owner; correctness review; safe retention of raw evidence; timely access and decisions. |
| Maintainer responsibilities | Use the published product boundary; keep support records redacted; do not request or retain source passwords in chat; report unsupported cases; stop on unexpected authorization results. |
| Exit | End at term completion, pre-agreed stop, or unsupported/unsafe condition. Follow-on work requires a separate written decision. |

Any change in data boundary, source type/version, required availability, or
customization invalidates this card until the scope, price, and responsibilities
are reviewed again.

## Before the conversation

1. Link the relevant adoption evidence from [#458](https://github.com/RhinoLink-Tech/data-fabric/issues/458) and the exact product revision/profile. State its limits.
2. Select one recurring task, baseline workflow, correct result, and expected
   allowed/denied access before demonstrating Data Fabric. Use the
   [real-team protocol](../validation/real-team-pilot-evidence.md) for data and
   evidence handling.
3. Choose one actual fixed price and term; obtain owner approval before showing
   it externally. Record the approval reference privately.
4. Confirm that the requested boundary matches a supported release. Do not sell
   an experimental driver, a marketplace preview, or a future feature as a
   contractual deliverable.
5. Confirm that the customer accepts self-hosting and retains credentials,
   access decisions, and production operations.

## Evidence and economics record

Keep detailed notes in approved private storage. Commit only a redacted,
aggregate result or opaque evidence reference.

| Area | Record for each attempt | Never infer from |
| --- | --- | --- |
| Decision maker and problem | Role, measurable problem, current workaround, decision date, and response | Installer enthusiasm or a user interview without buying authority |
| Offer response | Sent date, exact approved scope/price/term, accepted / rejected / deferred / changed, objections | A draft, verbal interest, or a request for more information |
| Commitment stage | `no offer`, `quote sent`, `paid evaluation`, `paid pilot`, `recurring purchase`, or `rejected` | Any earlier stage |
| Customer outcome | Task correctness, expected deny, setup/reuse effort, operator assessment, stop conditions | Synthetic tests or generic product claims |
| Maintainer cost | Active hours by role, elapsed waiting, support contacts, troubleshooting, custom work, third-party cost, and unplanned risk | A successful demo with uncounted support |
| Configuration variance | Source/version, deployment profile, policy, identity provider, network/TLS constraint, and any exception | A different customer or unpinned image |

Calculate the economic result explicitly:

```text
contribution_before_risk = approved_price - third_party_cost - maintainer_active_hours * internal_hourly_cost
support_load = maintainer_active_hours + scheduled_support_hours + unplanned_support_hours
```

Record uncertainty rather than guessing: unknown internal hourly cost,
unmeasured customer effort, or a one-off discount means the result is
inconclusive, not positive.

## Decision scorecard

Complete after the decision-maker response and the pilot/stop evidence exist.

| Decision | Minimum condition | Result to record |
| --- | --- | --- |
| Continue | A relevant buyer accepts the scoped responsibility split; the task and authorization outcomes meet pre-agreed rules; support/cost fits the approved economics; no unremediated unsafe allow. | The next fixed scope, why it is reusable, and which evidence supports it. |
| Change | Interest exists but the scope, source boundary, delivery method, price, or support model is wrong. | The observed objection, one bounded revised hypothesis, and what will be re-tested. |
| Stop | No measurable buyer problem, rejected offer, unsupported required boundary, unsafe result, or support/cost fails the stated limit. | The attempted steps, evidence reference, owner decision, and what is explicitly not being built. |

An actual rejection or stop is a successful validation outcome when recorded
honestly. Do not convert an unpaid pilot into recurring revenue or use a
positive technical result to imply willingness to pay.

## Public reporting boundary

A public update may state only the approved scope, artifact/release identity,
aggregate effort/cost ranges when approved, terminal decision, and links to
redacted evidence. It must not name participants, expose credentials or source
metadata, publish raw prompts/rows, disclose an unapproved price, or promise a
new support level.

The 2026-12-08 **Change/defer** decision is the terminal record for the current
[#459](https://github.com/RhinoLink-Tech/data-fabric/issues/459) scope and
updates [#439](https://github.com/RhinoLink-Tech/data-fabric/issues/439). It
does not claim that the original buyer/offer validation criteria were met; those
criteria are deliberately deferred to a future, separately authorized issue.
