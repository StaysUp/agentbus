- **An agent can say what its machine must have**, in its own `needs`, set
  when it is made and changed by an edit. Its turns run only on a machine that
  has all of `from.needs` and all of `needs`, so a daily automation's agent can
  stay on the machine that is always on: label it `always-on` and need that.
- **A need's name may be any label's name**, such as `always-on`, in a
  package's `needs.runner` too.
