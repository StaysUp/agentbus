- An allow entry of git and only its options, such as `git -C repo` or
  `git --no-pager`, no longer allows every git command (`git push --force`
  too). It allows nothing, and saving one to allow is refused with a reason
  that asks for the subcommand. In ask or forbid it still covers every git
  command, and "always" on a command it holds adds that command's own entry.
