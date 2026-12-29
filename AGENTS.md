# PockerGW

Lets agree what we build before we start writing code.
And end each turn with a summary of what was changed in each file and why.

## House rules

* e2e tests > integration tests < unit tests.
* Makefile is the build pipeline, update it when needed.
* `*.http` files are for users, agents no touchy.
* Comments:
    * Dont say with 3 lines what can be said with 1 line.
    * Dont say with one line what a few words on the same line could.
    * Dont use a few words when a well named variable or function will do.
* Logging:
    * log/slog always.
