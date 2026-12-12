import subprocess
import sys


def main():
    """Run the build."""
    subprocess.run(["make", "all"], check=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
