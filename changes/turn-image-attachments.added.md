- **Image attachments on turns** via `POST /api/v0/attachments` and
  `POST /api/v0/turns` `attachments`, delivered across all model harnesses and
  kept in conversation history and own replay. Leaves out sweeping unreferenced
  uploads and including prior images in cross-harness plain-text transcripts.
- **Runner protocol 14.** Run the same AgentBus release on control and every
  runner so runners materialize turn image attachments.
