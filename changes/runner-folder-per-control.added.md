- **A machine can work for more than one control.** AgentBus gives each control
  a machine joins a runner folder of its own, so a machine that runs
  `agentbus up` can join a second control with no folder named. `agentbus
  runner -server URL` finds the right one. The folder a machine has now stays
  where it is, and `AGENTBUS_RUNNER_HOME` still wins (#998).
