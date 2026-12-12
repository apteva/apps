# Processes 0.35.0

The pipeline card shows counts of completed and required steps. It prioritizes
running workflows, then other open workflows, then the newest finished run.
It excludes optional steps and private workflow text. Existing AppBus topics
refresh the card and carry typed lifecycle transitions. This release adds no
database migrations or additional event publishers.
