{
  description = "Terraform provider development shell";

  inputs.quest.url = "github:kixel-ai/quest";
  inputs.nixpkgs.follows = "quest/nixpkgs";

  outputs =
    { nixpkgs, ... }:
    {
      devShells = nixpkgs.lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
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
              pkgs.opentofu
              pkgs.jq
              pkgs.just
            ];
          };
        }
      );
    };
}
