- **A turn is no longer lost when control answers its start too slowly.** A
  runner that did not hear control's answer to a turn's start sends it again,
  and control now counts each one as a sign of life. Before, a turn whose
  start answers kept arriving too late ended `runner_lost` 30 s after the
  first start, though its runner never stopped calling.
