{
  description = "Terraform provider development shell";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { nixpkgs, ... }:
    {
      devShells = nixpkgs.lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ] (system:
        let
          pkgs = import nixpkgs {
            inherit system;
            # tfplugindocs needs Terraform's registry address.
            config.allowUnfreePredicate = pkg: nixpkgs.lib.getName pkg == "terraform";
          };
        in
        {
          # mkShell also supplies the C compiler required by go test -race.
          default = pkgs.mkShell {
            packages = [
              pkgs.go_1_26
              pkgs.terraform
              pkgs.just
            ];
          };
        }
      );
    };
}
