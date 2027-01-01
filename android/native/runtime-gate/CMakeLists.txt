cmake_minimum_required(VERSION 4.0.2)
project(seraph_runtime_initialization_gate VERSION 0.1.0 LANGUAGES C CXX ASM)

if(NOT ANDROID OR NOT ANDROID_ABI STREQUAL "arm64-v8a")
  message(FATAL_ERROR "Use the Android NDK for arm64-v8a.")
endif()

# The top-level bootstrap includes this target only when its observer is selected.
# An enabled standalone build still requires the caller to arm before Unity loads.
option(SERAPH_INIT_GATE_ENABLED "Build the pinned IL2CPP initialization observer" OFF)
option(SERAPH_INIT_GATE_BUILD_FIXTURE "Build the standalone mocked callback boundary fixture" OFF)
set(SERAPH_SHADOWHOOK_SOURCE_DIR "" CACHE PATH "Unmodified official ShadowHook v2.0.1 checkout")

add_library(seraph_runtime_init_gate STATIC init_gate.cpp)
target_compile_features(seraph_runtime_init_gate PRIVATE cxx_std_17)
target_compile_definitions(seraph_runtime_init_gate PRIVATE
  SERAPH_INIT_GATE_ENABLED=$<BOOL:${SERAPH_INIT_GATE_ENABLED}>)
target_compile_options(seraph_runtime_init_gate PRIVATE
  -Wall -Wextra -Wpedantic -Werror -fvisibility=hidden -fstack-protector-strong)
target_include_directories(seraph_runtime_init_gate PUBLIC "${CMAKE_CURRENT_SOURCE_DIR}")
set_target_properties(seraph_runtime_init_gate PROPERTIES
  CXX_EXTENSIONS OFF POSITION_INDEPENDENT_CODE ON)

if(SERAPH_INIT_GATE_ENABLED)
  if(NOT EXISTS "${SERAPH_SHADOWHOOK_SOURCE_DIR}/shadowhook/src/main/cpp/include/shadowhook.h")
    message(FATAL_ERROR "Provide the pinned official ShadowHook v2.0.1 checkout.")
  endif()
  find_package(Git REQUIRED)
  execute_process(COMMAND "${GIT_EXECUTABLE}" -C "${SERAPH_SHADOWHOOK_SOURCE_DIR}" rev-parse HEAD
    OUTPUT_VARIABLE SERAPH_SHADOWHOOK_COMMIT OUTPUT_STRIP_TRAILING_WHITESPACE
    COMMAND_ERROR_IS_FATAL ANY)
  if(NOT SERAPH_SHADOWHOOK_COMMIT STREQUAL "854c775c2c3676e57a0f383597ebf420b5204161")
    message(FATAL_ERROR "ShadowHook source commit does not match the reviewed v2.0.1 release.")
  endif()
  execute_process(COMMAND "${GIT_EXECUTABLE}" -C "${SERAPH_SHADOWHOOK_SOURCE_DIR}" status --porcelain
    OUTPUT_VARIABLE SERAPH_SHADOWHOOK_CHANGES OUTPUT_STRIP_TRAILING_WHITESPACE
    COMMAND_ERROR_IS_FATAL ANY)
  if(NOT SERAPH_SHADOWHOOK_CHANGES STREQUAL "")
    message(FATAL_ERROR "The pinned ShadowHook source checkout must be unmodified.")
  endif()
  add_subdirectory("${SERAPH_SHADOWHOOK_SOURCE_DIR}/shadowhook/src/main/cpp"
    shadowhook-reviewed EXCLUDE_FROM_ALL)
  # Upstream builds with NDK 23.2/Clang 12 and -Weverything. These warnings were
  # reviewed for its C11/syscall code when building with NDK 30/Clang 21. Keep
  # -Werror and format diagnostics; the one enum/log signedness warning remains
  # visible rather than modifying the official source or disabling -Wformat.
  target_compile_options(shadowhook PRIVATE
    -Wno-declaration-after-statement -Wno-global-constructors
    -Wno-implicit-int-conversion-on-negation -Wno-implicit-void-ptr-cast
    -Wno-jump-bypasses-init -Wno-reserved-identifier -Wno-unsafe-buffer-usage -Wno-unused-macros
    -Wno-error=format)
  target_compile_options(shadowhook_nothing PRIVATE
    -Wno-global-constructors -Wno-unsafe-buffer-usage)
  # The upstream version map lists two ARM-only glue symbols for both ABIs.
  # New LLD treats their absence in ARM64 as an error; preserve the older NDK
  # behavior without adding symbols or editing the pinned upstream source.
  target_link_options(shadowhook PRIVATE -Wl,--undefined-version)
  target_include_directories(seraph_runtime_init_gate PRIVATE
    "${SERAPH_SHADOWHOOK_SOURCE_DIR}/shadowhook/src/main/cpp/include")
  target_link_libraries(seraph_runtime_init_gate PUBLIC shadowhook)
  target_link_libraries(seraph_runtime_init_gate PUBLIC dl log)
endif()

if(SERAPH_INIT_GATE_BUILD_FIXTURE)
  if(NOT EXISTS "${SERAPH_SHADOWHOOK_SOURCE_DIR}/shadowhook/src/main/cpp/include/shadowhook.h")
    message(FATAL_ERROR "The callback fixture needs the reviewed public ShadowHook header.")
  endif()
  add_executable(seraph_init_gate_fixture tests/callback_fixture.cpp)
  target_compile_features(seraph_init_gate_fixture PRIVATE cxx_std_17)
  target_compile_options(seraph_init_gate_fixture PRIVATE -Wall -Wextra -Wpedantic -Werror)
  target_compile_definitions(seraph_init_gate_fixture PRIVATE SERAPH_INIT_GATE_ENABLED=1)
  target_include_directories(seraph_init_gate_fixture PRIVATE
    "${SERAPH_SHADOWHOOK_SOURCE_DIR}/shadowhook/src/main/cpp/include")
  target_link_libraries(seraph_init_gate_fixture PRIVATE dl log)
  target_link_options(seraph_init_gate_fixture PRIVATE
    -Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384 -Wl,-z,relro,-z,now)
endif()
