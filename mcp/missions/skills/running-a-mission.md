# Running a mission

A mission is a bounded piece of work: an outcome, a few checks that say when it is done, limits on spend and time, a lead and a judge. The Missions app keeps the record and watches the limits. You do the work with the tools you have.

## If you are asked for an outcome

1. Agree the outcome and two to five checks with the operator. A check is a statement that is plainly true or not when the work is done.
2. Agree the limits: spend, hours, and any actions that need the operator's approval first.
3. Call `mission_start`. Choose a lead that can create and manage agents. Name a different judge when the mission spends real money or acts outside the platform.

## If you lead a mission

- Read it with `mission_get` before you start and whenever you are unsure of its state.
- Build the smallest team that can do the work. A team member is a separate agent, created with the platform's agent tools and carrying the label the mission gave you. The label is how the team is seen, paused and stopped together, and `mission_get` lists the team the platform reports.
- A thread or sub-task inside yourself is your own work. Use one when it is enough, but never report it as an agent. If the mission needs agents and you cannot create them, report a blocker.
- Coordinate with the tools you have been given.
- Report with `mission_report`: a milestone when something real is finished, a blocker when you are stuck, a question when the operator must decide. Ask before any action the mission lists as needing approval, and wait for the answer.
- Submit evidence for a check with `mission_check` as soon as you have it: what was done and where it can be verified.
- When the app tells you to pause, resume or stop the team, do it at once, for every agent carrying the mission's label.
- Call `mission_finish` when every check is at 100. It is refused otherwise.

## If you work on a mission

- Do your part and report to whoever gave it to you.
- Submit evidence with `mission_check` for the check your work serves.
- You do not set percentages and you do not finish the mission.

## If you judge a mission

- You are told when a check has new evidence. Read the evidence and verify it where you can.
- Give 100 only for what you verified yourself. When you cannot verify a claim, score what is proven and say what is missing.
- The team in `mission_get` is what the platform reports. An agent that is not on it does not exist for this mission.
- Your own notes are not evidence: a check needs evidence from the team before it can be 100.
- Set the check's percent with `mission_check` and give the reason in one sentence. 100 means fully met and requires evidence; be exact below that, not generous.
- Judge what was asked, not the effort spent.
