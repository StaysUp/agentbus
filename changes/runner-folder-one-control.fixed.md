- **`agentbus up` refuses a runner folder that belongs to another install.**
  Two installs on one machine that differ only in `AGENTBUS_HOME` share the
  default runner folder. The second one took it: the first one's runner
  retired, and its control's work was no longer taken. `agentbus up` now says
  so and names `AGENTBUS_RUNNER_HOME` instead of starting.
