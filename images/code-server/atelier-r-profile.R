# Atelier: a new Ark R session in VS Code starts with the workspace that the session of
# the same name had when this VS Code session was suspended (saved by before-suspend):
# its objects, attached packages and working directory. Once only: the saved files
# are renamed to .restored. Other R (a terminal, Rscript) is left alone.
if (interactive() && nzchar(Sys.getenv("ARK_CONNECTION_FILE")) && nzchar(Sys.getenv("ATELIER_USER_DATA_DIR"))) local({
  name <- basename(dirname(Sys.getenv("ARK_CONNECTION_FILE")))
  f <- file.path(Sys.getenv("ATELIER_USER_DATA_DIR"), "ark-workspaces", paste0(name, ".RData"))
  if (!file.exists(f)) return(invisible())
  restore <- function(...) {
    try({
      meta <- tryCatch(readRDS(paste0(f, ".meta")), error = function(e) NULL)
      n <- length(load(f, envir = .GlobalEnv))
      # Attached from the bottom of the search path up, so the order matches.
      for (p in rev(setdiff(meta$packages, .packages()))) {
        try(suppressPackageStartupMessages(library(p, character.only = TRUE)), silent = TRUE)
      }
      if (is.character(meta$wd) && dir.exists(meta$wd)) setwd(meta$wd)
      file.rename(f, paste0(f, ".restored"))
      file.rename(paste0(f, ".meta"), paste0(f, ".meta.restored"))
      message("Atelier: restored ", n, " objects, as they were when this session was suspended.")
    }, silent = TRUE)
  }
  # After the default packages are attached, so restored ones go above them, as they were.
  last <- utils::tail(getOption("defaultPackages"), 1)
  if (length(last) == 1 && !(last %in% .packages())) {
    setHook(packageEvent(last, "attach"), restore)
  } else {
    restore()
  }
})
