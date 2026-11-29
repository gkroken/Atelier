# Atelier: after each command typed at an interactive R prompt (krarkode's Ark console,
# or R in a terminal), record the time in /tmp/atelier-activity, as the Atelier
# activity extension does for the editor. Typing into a program in a terminal is
# otherwise invisible to it, so a session where someone works only in the R console
# would look idle. Batch R (Rscript) isn't interactive and doesn't count.
if (interactive()) local({
  path <- "/tmp/atelier-activity"
  addTaskCallback(function(...) {
    try({
      tmp <- paste0(path, ".", Sys.getpid())
      writeLines(format(as.integer(Sys.time())), tmp)
      file.rename(tmp, path)
    }, silent = TRUE)
    TRUE
  }, name = "atelier-activity")
})
