# Prints the R packages a project folder uses, one per line: what renv::dependencies
# finds (library() calls and the like, and a DESCRIPTION at the top), plus the
# Depends/Imports/LinkingTo/Suggests of every DESCRIPTION further down (a folder of
# packages, a monorepo: renv reads only the top one; Suggests too, since developers
# run the tests). Not the DESCRIPTIONs of installed packages or check output: renv's
# and packrat's libraries, *.Rcheck folders and hidden folders, which renv skips too.
#   Rscript r-project-deps.R <project folder> <output file>
args <- commandArgs(trailingOnly = TRUE)
project <- normalizePath(args[[1]])
d <- renv::dependencies(project, quiet = TRUE, progress = FALSE)$Package
files <- list.files(project, "^DESCRIPTION$", recursive = TRUE)
files <- files[!grepl("(^|/)(renv|packrat)/|\\.Rcheck(/|$)|(^|/)\\.", files)]
for (f in file.path(project, files)) {
  dcf <- read.dcf(f)
  fields <- intersect(c("Depends", "Imports", "LinkingTo", "Suggests"), colnames(dcf))
  p <- trimws(sub("\\(.*", "", unlist(strsplit(gsub("\\s+", " ", dcf[1, fields]), ","))))
  d <- c(d, p[nzchar(p) & p != "R"])
}
writeLines(sort(unique(d)), args[[2]])
