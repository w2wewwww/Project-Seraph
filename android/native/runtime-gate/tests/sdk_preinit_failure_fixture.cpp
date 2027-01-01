// Reuse the existing mock/module harness, but execute only these new positive
// fail-stop cases. No old callback suite, game, VM, SDK or network is invoked.
#define main unused_prior_callback_main
#include "callback_fixture.cpp"
#undef main
#include <sys/wait.h>
namespace {
bool accept_auxiliary = false;
bool auxiliary(const void*, std::size_t) noexcept { return accept_auxiliary; }
void ready_auxiliary(std::uintptr_t) noexcept {}
void cancel_auxiliary() noexcept {}
void inject(unsigned failure, Module& module) {
    if (failure >= 1 && failure <= 3) mock.fail_hook = static_cast<int>(failure);
    else if (failure >= 4 && failure <= 6) mock.null_original_hook = static_cast<int>(failure - 3);
    else if (failure == 7) module.memory[0x210] ^= 1;
    else if (failure == 8) module.memory[seraph::kInit] ^= 1;
    else if (failure == 9) module.info.dlpi_phdr = nullptr;
    else if (failure == 11) { mock.fail_hook = 2; mock.fail_unhook = 1; }
}
void test_child(unsigned failure, bool positive) {
    const auto child = fork();
    require(child >= 0, "failure fixture fork failed");
    if (child == 0) {
        reset();
        if (positive) {
            if (!seraph::register_runtime_auxiliary_observer(auxiliary, ready_auxiliary, cancel_auxiliary)) _exit(98);
        }
        Module module;
        inject(failure, module);
        accept_auxiliary = false;
        module.load();
        // If positive failure incorrectly falls through, this marker proves
        // later constructor/SDK-side code would still have become reachable.
        _exit(positive ? 90 : 0);
    }
    int status = 0;
    require(waitpid(child, &status, 0) == child && WIFEXITED(status), "failure child did not exit normally");
    require(WEXITSTATUS(status) == (positive ? 70 : 0), "positive start was not stopped before original body");
}
}
int main() {
    try {
        for (unsigned failure = 1; failure <= 11; ++failure) test_child(failure, true);
        test_child(1, false); test_child(7, false); test_child(8, false);
        std::puts("{\"passed\":true,\"cases\":14,\"positiveFailStopCases\":11,\"defaultOffFallthroughCases\":3,\"scope\":\"actual preinit failure/rollback branches with mocked backend; no game/VM/network\"}");
        return 0;
    } catch (...) { std::puts("{\"passed\":false,\"scope\":\"positive preinit fail-stop\"}"); return 1; }
}
