# Atelier: R in VS Code never waits forever on a question to the editor.
# Ark asks the front end some things and waits for the answer: "save all files"
# (rstudioapi::documentSaveAll, first thing in devtools::load_all/document/test/check
# and golem), a password (rstudioapi::askForPassword, and askpass, so keyring::key_set),
# the active editor's contents, and so on. krarkode (0.1.2) never answers them: its
# console doesn't connect to the kernel's Jupyter stdin channel at all, where Ark sends
# these as rpc_request (and readline() input as input_request), so R hangs until it is
# interrupted. Ark has already set up tools:positron (and options(askpass)) when this
# runs, so its request functions are replaced here: saving is left to the user (with
# one note), and the rest stop at once with an error that says why and what to do
# instead. The console can't stand in for a question either (readline() hangs the same
# way). Calls that need no answer (messages, opening a file or a URL) still go to VS
# Code. Remove this once krarkode answers Ark on the stdin channel.
if (interactive() && "tools:positron" %in% search()) local({
  ui <- as.environment("tools:positron")
  limit <- "R in VS Code can't get an answer from VS Code yet (a krarkode limitation)"
  cannot <- function(what) {
    force(what)
    function(...) stop("Atelier: ", what, " needs an answer from VS Code, and ", limit,
                       ", so it stops here instead of waiting forever.", call. = FALSE)
  }
  # A question to the user: R in a terminal can ask it (with the typing hidden, for a
  # password), and keyring keeps what is stored there for R in VS Code too.
  question <- function(what) {
    force(what)
    function(...) stop("Atelier: ", what, ", and ", limit, ". Run this step in R in a ",
                       "terminal instead (Terminal > New Terminal, then R).", call. = FALSE)
  }
  noted <- FALSE
  replace <- list(
    .ps.ui.executeCommand = function(command) {
      if (!startsWith(command, "workbench.action.files.save")) {
        return(cannot(paste0("Running the VS Code command \"", command, "\""))())
      }
      if (!noted) {
        noted <<- TRUE
        message("Atelier: R can't ask VS Code to save open files, so changes you haven't ",
                "saved are left out. Save first (Ctrl+S), or turn on File > Auto Save.")
      }
      invisible(NULL)
    },
    .ps.ui.askForPassword = question("Asking for a password (askpass, keyring::key_set)"),
    .ps.ui.showPrompt = question("Asking a question (rstudioapi::showPrompt)"),
    .ps.ui.showQuestion = question("Asking a question (rstudioapi::showQuestion)"),
    .ps.ui.showDialog = function(title, message) {
      message(title, ": ", message)
      invisible(NULL)
    },
    .ps.ui.workspaceFolder = function() NULL,
    .ps.ui.LastActiveEditorContext = cannot("Reading the active editor (rstudioapi::getActiveDocumentContext)"),
    .ps.ui.modifyEditorSelections = cannot("Changing the editor's text (rstudioapi::modifyRange, insertText)"),
    .ps.ui.newDocument = cannot("Opening a new document (rstudioapi::documentNew)"),
    .ps.ui.executeCode = cannot("Sending code to the console (rstudioapi::sendToConsole)"),
    .ps.ui.evaluateWhenClause = cannot("Asking VS Code about its state"),
    .ps.ui.debugSleep = cannot("debugSleep")
  )
  # Ark's own functions (the rstudioapi shims in tools:rstudio among them) find these in
  # Ark's private environments, not on the search path: replace them there too.
  places <- list(ui)
  for (f in list(get(".ps.ui.executeCommand", envir = ui),
                 get0(".rs.api.documentSaveAll", envir = as.environment("tools:rstudio")))) {
    e <- if (is.function(f)) environment(f) else NULL
    while (is.environment(e) && !identical(e, baseenv()) && !identical(e, emptyenv())) {
      places[[length(places) + 1]] <- e
      e <- parent.env(e)
    }
  }
  for (name in names(replace)) for (e in places) {
    if (exists(name, envir = e, inherits = FALSE) && !bindingIsLocked(name, e)) {
      assign(name, replace[[name]], envir = e)
    }
  }
  # Ark's askpass handler finds the original through its own environment; set it anew.
  options(askpass = function(prompt) get(".ps.ui.askForPassword", envir = ui)(prompt))
})
