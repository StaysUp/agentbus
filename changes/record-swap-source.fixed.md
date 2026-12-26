- `record compact` and `record swap` refuse a symlink at the original
  record's path, so compact never reports a copy ready for a swap that
  would refuse it, and the backup cannot depend on the link's target.
