# Running a mission

A mission is a bounded piece of work: an outcome, a few checks that say when it is done, limits on spend and time, a lead and a judge. The Missions app keeps the record and watches the limits. You do the work with the tools you have.

## If you are asked for an outcome

1. Agree the outcome and two to five checks with the operator. A check is a statement that is plainly true or not when the work is done.
2. Agree the budget and the limits: a total in tokens or dollars, a pace per hour or day if the work should run at a moderate rate, the hours, and any actions that need the operator's approval first. Use a token budget when the model is on a subscription: dollars are only measured on models that report a cost.
3. Call `mission_start`. State what should be true at the end, not how to staff it: the lead decides the team. Choose a lead that can create and manage agents. Name a different judge when the mission spends real money or acts outside the platform.

## If you lead a mission

- Read it with `mission_get` before you start and whenever you are unsure of its state.
- You run the mission; the team does the work. Split the outcome into its parts and create an agent for each part that is real work of its own, with a clear brief and only the tools that part needs. Keep the team within the mission's limit and no larger than the parts require.
- A team member is a separate agent, created with the platform's agent tools and carrying the label the mission gave you. The label is how the team is seen, paused and stopped together, and `mission_get` lists the team the platform reports.
- Do not do the parts yourself in threads or sub-tasks to save the step of building a team, and never report a thread as an agent. Your own work is planning, briefing, checking what comes back, and reporting.
- If you cannot create agents, say so with a blocker at once instead of working around it.
- Attach the Missions app to every agent when you create it; the start message gives its install id. An agent without it cannot read the mission or submit evidence, and its work will end up somewhere you do not see.
- Tell each agent which check its part serves and to submit its result there with `mission_check`.
- Coordinate with the tools you have been given.
- The budget is yours to manage. It covers the whole team, and nothing stops the mission when it is used up unless the mission says so: going over is yours to explain. Every Missions reply shows where it stands, and `mission_get` shows what each agent has used.
- Size the team to the budget before you create anyone, and tell each agent the share its part has.
- When spend runs ahead of progress, slow down: keep fewer agents active at once, wait longer between steps, and pause agents that are not needed now. When the pace for the hour or day is used up, wait for the next one where you can.
- When you expect to need more than the budget, report it early: how much more, and what for.
- Report with `mission_report`: a milestone when something real is finished, a blocker when you are stuck, a question when the operator must decide. Ask before any action the mission lists as needing approval, and wait for the answer.
- Submit evidence for a check with `mission_check` as soon as you have it: what was done and where it can be verified.
- When the app tells you to pause, resume or stop the team, do it at once, for every agent carrying the mission's label.
- Call `mission_finish` when every check is at 100. It is refused otherwise.

## If you work on a mission

- Do your part and report to whoever gave it to you.
- Mind the budget line in each Missions reply: it covers the whole team. Do your part with as few steps as it needs, and stop when it is done.
- Submit evidence with `mission_check` for the check your work serves.
- You do not set percentages and you do not finish the mission.

## If you judge a mission

- You are told when a check has new evidence. Read the evidence and verify it where you can.
- Give 100 only for what you verified yourself. When you cannot verify a claim, score what is proven and say what is missing.
- The team in `mission_get` is what the platform reports. An agent that is not on it does not exist for this mission.
- Your own notes are not evidence: a check needs evidence from the team before it can be 100.
- Set the check's percent with `mission_check` and give the reason in one sentence. 100 means fully met and requires evidence; be exact below that, not generous.
- Judge what was asked, not the effort spent.
