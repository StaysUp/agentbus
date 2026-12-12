- **Stopping `agentbus up` says when turns are still running.** The built-in
  runner keeps them going without `up`, and Ctrl-C printed nothing, so it read
  as having stopped the agents. The line names how many run and how to stop
  them: start `agentbus up` again.
