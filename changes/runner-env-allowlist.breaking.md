- **A turn in a home of its own keeps only an allow list of the environment**
  (PATH, the locale, the temp folder, proxies, what AgentBus sets), so a
  runner's GH_TOKEN or cloud keys no longer reach its agents; name others with
  the new `-pass-env A,B` on `up` and `runner`.
