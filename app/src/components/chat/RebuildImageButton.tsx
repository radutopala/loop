import { useImageBuild } from "../../hooks/useImageBuild";
import { failedImageIn } from "../../utils/imageBuild";
import { ImageBuildActions } from "../shared/ImageBuildActions";

/** Offers to rebuild the image, below a message saying a run failed because of it. */
export function RebuildImageButton({ content }: { content: string }) {
  const image = failedImageIn(content);
  return image ? <RebuildImage image={image} /> : null;
}

function RebuildImage({ image }: { image: string }) {
  const build = useImageBuild(image);
  return (
    build && (
      <div data-testid="chat-image-rebuild" style={{ marginTop: 6 }}>
        <ImageBuildActions build={build} builtText="Built. Send your message again." />
      </div>
    )
  );
}
