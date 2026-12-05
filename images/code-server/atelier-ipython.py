# Atelier: installed as /etc/ipython/ipython_kernel_config.py (PYTHON=1), which every
# IPython kernel reads, also one in a project's .venv. In a Python session of
# krarkode's Console (the kernels it starts have ARK_CONNECTION_FILE set), record the
# time in /tmp/atelier-activity after each cell, as atelier-activity.R does for R:
# typing in the Console is invisible to the Atelier activity extension, so a session
# where someone works only there would look idle. Other kernels (Quarto rendering a
# document) are batch work and don't count.
import os

if os.environ.get("ARK_CONNECTION_FILE"):
    c.IPKernelApp.exec_lines = [  # noqa: F821 (c is the config IPython passes in)
        """
def _atelier_activity(*_):
    import os, time
    try:
        tmp = "/tmp/atelier-activity.%d" % os.getpid()
        with open(tmp, "w") as f:
            f.write("%d\\n" % int(time.time()))
        os.replace(tmp, "/tmp/atelier-activity")
    except Exception:
        pass
get_ipython().events.register("post_run_cell", _atelier_activity)
del _atelier_activity
"""
    ]
